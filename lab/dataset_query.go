package lab

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Fahaxiki123/device-workbench/storage"
)

type datasetStamp struct {
	Query    storage.LabQuery `json:"query"`
	Revision int32            `json:"revision"`
	Fence    int64            `json:"fence"`
	Before   int64            `json:"before"`
	Expires  int64            `json:"expires"`
}

func (g *operatorGate) encodeStamp(stamp datasetStamp) string {
	body, _ := json.Marshal(stamp)
	mac := hmac.New(sha256.New, g.signingKey[:])
	mac.Write(body)
	return base64.RawURLEncoding.EncodeToString(body) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (g *operatorGate) decodeStamp(s string) (datasetStamp, bool) {
	var token datasetStamp
	if len(s) > 2048 {
		return token, false
	}
	a, b, ok := strings.Cut(s, ".")
	if !ok {
		return token, false
	}
	enc := base64.RawURLEncoding.Strict()
	raw, err := enc.DecodeString(a)
	if err != nil {
		return token, false
	}
	sig, err := enc.DecodeString(b)
	if err != nil {
		return token, false
	}
	mac := hmac.New(sha256.New, g.signingKey[:])
	mac.Write(raw)
	if !hmac.Equal(sig, mac.Sum(nil)) || json.Unmarshal(raw, &token) != nil || token.Revision < 1 || token.Fence < 0 || token.Before < 0 ||
		token.Before > token.Fence || token.Expires <= time.Now().Unix() {
		return datasetStamp{}, false
	}
	return token, true
}

func (b *Bench) parseDatasetQuery(w http.ResponseWriter, r *http.Request, target any) bool {
	if !b.requireOperator(w, r, true) {
		return false
	}
	return parseDatasetBody(w, r, target)
}

func parseDatasetBody(w http.ResponseWriter, r *http.Request, target any) bool {
	ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || ct != "application/json" {
		previewError(w, http.StatusUnsupportedMediaType, "只接受 JSON 查询")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err = dec.Decode(target); err != nil || dec.Decode(new(any)) != io.EOF {
		previewError(w, http.StatusBadRequest, "查询格式错误或超过限制")
		return false
	}
	return true
}

func datasetQueryFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrDatasetRevision):
		previewError(w, http.StatusConflict, "表字段已修改，请重新查询再翻页或导出")
	case errors.Is(err, storage.ErrQueryFilter):
		previewError(w, http.StatusUnprocessableEntity, "检查目标表、设备、时间范围、数值条件和分页参数")
	case errors.Is(err, storage.ErrDatasetMissing):
		previewError(w, http.StatusNotFound, "该数据表不可用")
	case errors.Is(err, storage.ErrSortLimit):
		previewError(w, http.StatusUnprocessableEntity, "数值排序最多处理 20,000 条，请缩小筛选范围")
	case errors.Is(err, storage.ErrExportLimit):
		previewError(w, http.StatusUnprocessableEntity, "结果超过单次导出限制，请缩小筛选范围")
	default:
		previewError(w, http.StatusServiceUnavailable, "查询未完成，当前不显示替代数据")
	}
}

func (b *Bench) queryDataset(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, true) {
		return
	}
	b.queryDatasetAs(w, r, datasetAccess{gate: b.operator})
}
func (b *Bench) queryDatasetAs(w http.ResponseWriter, r *http.Request, access datasetAccess) {

	var req struct {
		Filter *storage.LabQuery `json:"filter,omitempty"`
		Cursor string            `json:"cursor,omitempty"`
		Limit  int               `json:"limit,omitempty"`
	}
	if !parseDatasetBody(w, r, &req) {
		return
	}
	var stamp datasetStamp
	var fence *int64
	if req.Cursor != "" {
		if req.Filter != nil {
			datasetQueryFailure(w, storage.ErrQueryFilter)
			return
		}
		var ok bool
		stamp, ok = access.decode(req.Cursor)
		if !ok || stamp.Before == 0 {
			previewError(w, http.StatusConflict, "分页凭据已失效，请重新查询")
			return
		}
		fence = &stamp.Fence
	} else if req.Filter != nil {
		stamp = datasetStamp{Query: *req.Filter, Expires: time.Now().Add(10 * time.Minute).Unix()}
	} else {
		datasetQueryFailure(w, storage.ErrQueryFilter)
		return
	}
	if !access.allows(stamp.Query) {
		previewError(w, http.StatusForbidden, "此查询不在当前只读授权范围")
		return
	}
	if req.Limit == 0 {
		req.Limit = 50
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	out, err := b.pg.DatasetReader(access.scope != nil).QueryDataset(ctx, stamp.Query, fence, stamp.Revision, stamp.Before, req.Limit, false)
	if err != nil {
		datasetQueryFailure(w, err)
		return
	}
	previous := stamp.Before
	stamp.Revision = out.Revision
	stamp.Fence = out.Fence
	stamp.Before = 0
	result := struct {
		storage.LabDatasetPage
		Snapshot string `json:"snapshot"`
		Next     string `json:"next,omitempty"`
	}{LabDatasetPage: out, Snapshot: access.gate.encodeStamp(stamp)}
	if out.More && len(out.Rows) > 0 {
		if stamp.Query.Sort != nil {
			stamp.Before = previous + int64(len(out.Rows))
		} else {
			stamp.Before = out.Rows[len(out.Rows)-1].Number
		}
		result.Next = access.gate.encodeStamp(stamp)
	}
	jsonReply(w, http.StatusOK, result)
}

// Escape formula-like column labels and text, while leaving actual numbers numeric.
func literalCSV(s string) string {
	t := strings.TrimLeftFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) })
	first, _ := utf8.DecodeRuneInString(t)
	if strings.HasPrefix(s, "\t") || strings.HasPrefix(s, "\r") || strings.HasPrefix(s, "\n") ||
		(t != "" && strings.ContainsRune("=+-@＝＋－＠", first)) {
		return "'" + s
	}
	return s
}

func valueCSV(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return literalCSV(x)
	case []byte:
		return literalCSV(string(x))
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	default:
		return literalCSV(fmt.Sprint(x))
	}
}

func (b *Bench) exportDataset(w http.ResponseWriter, r *http.Request) {
	if !b.requireOperator(w, r, true) {
		return
	}
	b.exportDatasetAs(w, r, datasetAccess{gate: b.operator})
}
func (b *Bench) exportDatasetAs(w http.ResponseWriter, r *http.Request, access datasetAccess) {

	var req struct {
		Snapshot string `json:"snapshot"`
	}
	if !parseDatasetBody(w, r, &req) {
		return
	}
	stamp, ok := access.decode(req.Snapshot)
	if !ok || stamp.Before != 0 {
		previewError(w, http.StatusConflict, "导出凭据已失效，请重新查询")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	out, err := b.pg.DatasetReader(access.scope != nil).QueryDataset(ctx, stamp.Query, &stamp.Fence, stamp.Revision, 0, 0, true)
	if err != nil {
		datasetQueryFailure(w, err)
		return
	}
	var buffer bytes.Buffer
	buffer.WriteString("\ufeff")
	cw := csv.NewWriter(&buffer)
	header := []string{"设备", "入库时间 (UTC)"}
	for _, f := range out.Columns {
		header = append(header, literalCSV(f.Label+" ["+f.Key+"]"))
	}
	_ = cw.Write(header)
	for _, row := range out.Rows {
		line := []string{strconv.Itoa(int(row.Device)), row.At.Format(time.RFC3339Nano)}
		for _, v := range row.Values {
			line = append(line, valueCSV(v))
		}
		_ = cw.Write(line)
	}
	cw.Flush()
	if err = cw.Error(); err != nil || buffer.Len() > 8<<20 {
		datasetQueryFailure(w, storage.ErrExportLimit)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="deviceworkbench-dataset.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(buffer.Bytes())
}

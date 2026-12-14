package lab

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
)

const journalMagic = "DeviceWorkbench synthetic telemetry 1\n"
const journalMaxBytes = 64 << 20
const journalMaxLine = 32 << 10
const recentLimit = 256

type record struct {
	Reading json.RawMessage `json:"reading"`
	CRC32   uint32          `json:"crc32"`
}

type journal struct {
	file     *os.File
	lock     string
	size     int64
	poisoned bool
}

type observations struct {
	latest map[uint16]Reading
	recent map[uint16][]Reading
}

func emptyObservations() observations {
	return observations{map[uint16]Reading{}, map[uint16][]Reading{}}
}

func (s *observations) add(r Reading) {
	s.latest[r.Device] = r
	rows := s.recent[r.Device]
	if len(rows) >= recentLimit {
		copy(rows, rows[1:])
		rows[len(rows)-1] = r
	} else {
		rows = append(rows, r)
	}
	s.recent[r.Device] = rows
}

func deviceRoute(d uint16) string {
	switch d {
	case 101:
		return "tcp-v2"
	case 202:
		return "udp-legacy"
	default:
		return ""
	}
}

func openJournal(path string) (j *journal, s observations, err error) {
	s = emptyObservations()
	if path == "" {
		return nil, s, nil
	}
	base, err := filepath.Abs(path)
	if err != nil {
		return nil, s, err
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(base))
	if err != nil {
		return nil, s, err
	}
	path = filepath.Join(dir, filepath.Base(base))
	if info, e := os.Lstat(path); e == nil && !info.Mode().IsRegular() {
		return nil, s, errors.New("journal must be a regular file, not a symlink or special file")
	} else if e != nil && !errors.Is(e, os.ErrNotExist) {
		return nil, s, e
	}
	lock := path + ".lock"
	if err = os.Mkdir(lock, 0700); err != nil {
		return nil, s, fmt.Errorf("cannot lock synthetic journal: %w", err)
	}
	opened := &journal{lock: lock}
	defer func() {
		if err != nil {
			opened.close()
		}
	}()
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	created := err == nil
	if errors.Is(err, os.ErrExist) {
		f, err = os.OpenFile(path, os.O_RDWR, 0600)
	}
	if err != nil {
		return nil, s, err
	}
	opened.file = f
	stat, err := f.Stat()
	if err != nil {
		return nil, s, err
	}
	if !stat.Mode().IsRegular() || stat.Size() > journalMaxBytes {
		return nil, s, errors.New("invalid synthetic journal file")
	}
	opened.size = stat.Size()
	if created {
		if _, err = io.WriteString(f, journalMagic); err != nil {
			return nil, s, err
		}
		if err = f.Sync(); err != nil {
			return nil, s, err
		}
		opened.size = int64(len(journalMagic))
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return nil, s, err
	}
	b := bufio.NewReaderSize(f, journalMaxLine)
	header, err := b.ReadSlice('\n')
	if err != nil || string(header) != journalMagic {
		return nil, s, errors.New("invalid synthetic journal header")
	}
	for {
		line, err := b.ReadSlice('\n')
		if errors.Is(err, io.EOF) && len(line) == 0 {
			break
		}
		if err != nil {
			return nil, s, errors.New("synthetic journal has an incomplete or oversized record")
		}
		var rec record
		var reading Reading
		if json.Unmarshal(line, &rec) != nil || crc32.ChecksumIEEE(rec.Reading) != rec.CRC32 ||
			json.Unmarshal(rec.Reading, &reading) != nil || reading.Device == 0 ||
			deviceRoute(reading.Device) != reading.Route || reading.At.IsZero() ||
			reading.Samples == 0 || reading.Samples != s.latest[reading.Device].Samples+1 {
			return nil, s, errors.New("synthetic journal record failed checksum or sequence validation")
		}
		id, _, _ := routeInfo(reading.Route)
		if reading.Projection.Profile != id || reading.Projection.Revision == 0 || len(reading.Projection.Values) == 0 {
			return nil, s, errors.New("synthetic journal record has no valid projection")
		}
		s.add(reading)
	}
	if end, e := f.Seek(0, io.SeekEnd); e != nil || end != opened.size {
		return nil, s, errors.New("synthetic journal changed while opening")
	}
	return opened, s, nil
}

// Append returns success only after the record syncs; callers must not publish
// a latest reading or update their counter after an error.
func (j *journal) append(r Reading) error {
	if j == nil {
		return nil
	}
	if j.poisoned || j.file == nil {
		return errors.New("synthetic journal unavailable")
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	line, err := json.Marshal(record{raw, crc32.ChecksumIEEE(raw)})
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if len(line) >= journalMaxLine || j.size+int64(len(line)) > journalMaxBytes {
		return errors.New("synthetic journal full; stop the demo before archiving it")
	}
	if n, e := io.Copy(j.file, bytes.NewReader(line)); e != nil || n != int64(len(line)) {
		j.poisoned = true
		return errors.New("synthetic journal write failed; inspect before restart")
	}
	if err = j.file.Sync(); err != nil {
		j.poisoned = true
		return errors.New("synthetic journal sync failed; inspect before restart")
	}
	j.size += int64(len(line))
	return nil
}

func (j *journal) close() {
	if j == nil {
		return
	}
	if j.file != nil {
		_ = j.file.Close()
		j.file = nil
	}
	_ = os.Remove(j.lock)
}

type historyResult struct {
	Storage string    `json:"storage"`
	Healthy bool      `json:"healthy"`
	Rows    []Reading `json:"rows"`
}

func (b *Bench) history(w http.ResponseWriter, r *http.Request) {
	q, err := strconv.ParseUint(r.URL.Query().Get("device"), 10, 16)
	if err != nil || deviceRoute(uint16(q)) == "" {
		previewError(w, http.StatusBadRequest, "请选择模拟终端 101 或 202")
		return
	}
	limit := 20
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, e := strconv.Atoi(raw); e != nil || n < 1 || n > recentLimit {
			previewError(w, http.StatusBadRequest, "数量必须在 1 至 256 之间")
			return
		} else {
			limit = n
		}
	}
	if b.pg != nil {
		h, err := pgRecent(r.Context(), b.pg, uint16(q), limit)
		if err != nil {
			previewError(w, http.StatusServiceUnavailable, "PostgreSQL 历史暂不可用")
			return
		}
		b.mu.RLock()
		healthy := b.storageErr == nil
		b.mu.RUnlock()
		jsonReply(w, http.StatusOK, historyResult{"postgres-lab", healthy, h})
		return
	}
	b.mu.RLock()
	mode := "memory"
	if b.journal != nil {
		mode = "lab-file"
	}
	src := b.observed.recent[uint16(q)]
	rows := make([]Reading, 0, min(limit, len(src)))
	for i := len(src) - 1; i >= max(0, len(src)-limit); i-- {
		rows = append(rows, src[i])
	}
	healthy := b.storageErr == nil
	b.mu.RUnlock()
	jsonReply(w, http.StatusOK, historyResult{mode, healthy, rows})
}

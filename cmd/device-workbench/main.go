package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"time"

	"github.com/Fahaxiki123/device-workbench/lab"
)

func main() {
	journal := flag.String("journal", "", "optional local file for synthetic telemetry; leave empty for memory")
	pgLab := flag.Bool("postgres-lab", false, "use isolated synthetic PostgreSQL database dw_lab via DW_LAB_POSTGRES")
	operatorEdit := flag.Bool("edit-lab-profiles", false, "enable protected loopback mapping edits with DW_LAB_OPERATOR_KEY and -postgres-lab")
	check := flag.Bool("check-lab-config", false, "read-only PostgreSQL 16 preflight; no listener, migration or sample")
	wireUDP := flag.Uint("synthetic-udp-address", 0, "opt in to one committed legacy synthetic template on IPv4 loopback")
	wireTCP := flag.Uint("synthetic-tcp-address", 0, "opt in to one committed v2 synthetic template on IPv4 loopback")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if *pgLab && *journal != "" {
		log.Fatal("choose either -postgres-lab or -journal")
	}
	var bench *lab.Bench
	var err error
	if *wireUDP > 65535 || *wireUDP != 0 && (!*operatorEdit || !*pgLab) {
		log.Fatal("-synthetic-udp-address requires a valid address and PostgreSQL operator mode")
	}
	if *wireTCP > 65535 || *wireTCP != 0 && (!*operatorEdit || !*pgLab) {
		log.Fatal("-synthetic-tcp-address requires a valid address and PostgreSQL operator mode")
	}
	if *operatorEdit && !*pgLab {
		log.Fatal("-edit-lab-profiles requires -postgres-lab")
	}
	viewerConfig := os.Getenv("DW_LAB_VIEWERS")
	readerDSN := os.Getenv("DW_LAB_READ_POSTGRES")
	if (viewerConfig == "") != (readerDSN == "") {
		log.Fatal("DW_LAB_VIEWERS and DW_LAB_READ_POSTGRES must be configured together")
	}
	if viewerConfig != "" && !*operatorEdit {
		log.Fatal("scoped readers require explicit PostgreSQL operator lab mode")
	}
	if *check {
		if *journal != "" || *wireTCP != 0 || *wireUDP != 0 || viewerConfig != "" || flag.NArg() != 0 {
			log.Fatal("-check-lab-config does not accept listeners, journal or scoped viewers")
		}
		report, err := lab.CheckPostgres(ctx, os.Getenv("DW_LAB_POSTGRES"), os.Getenv("DW_LAB_OPERATOR_KEY"), *operatorEdit)
		if err != nil {
			log.Fatal(err)
		}
		if err = json.NewEncoder(os.Stdout).Encode(report); err != nil {
			log.Fatal("cannot write preflight report")
		}
		return
	}
	if viewerConfig != "" {
		bench, err = lab.StartWithPostgresViewers(ctx, os.Getenv("DW_LAB_POSTGRES"), readerDSN, os.Getenv("DW_LAB_OPERATOR_KEY"), viewerConfig)
	} else if *operatorEdit {
		bench, err = lab.StartWithPostgresOperator(ctx, os.Getenv("DW_LAB_POSTGRES"), os.Getenv("DW_LAB_OPERATOR_KEY"))
	} else if *pgLab {
		bench, err = lab.StartWithPostgres(ctx, os.Getenv("DW_LAB_POSTGRES"))
	} else {
		bench, err = lab.StartWithJournal(ctx, *journal)
	}
	if err != nil {
		log.Fatal(err)
	}
	defer bench.Close()
	if *wireUDP != 0 {
		addr, err := bench.StartSyntheticUDP(ctx, uint16(*wireUDP))
		if err != nil {
			bench.Close()
			log.Fatal(err)
		}
		fmt.Fprintln(os.Stderr, "synthetic UDP listener (no commands):", addr)
	}
	if *wireTCP != 0 {
		addr, err := bench.StartSyntheticTCP(ctx, uint16(*wireTCP))
		if err != nil {
			bench.Close()
			log.Fatal(err)
		}
		fmt.Fprintln(os.Stderr, "synthetic TCP listener (no commands):", addr)
	}
	fmt.Println(bench.URL())
	step := time.NewTicker(time.Second)
	defer step.Stop()
	for v := uint32(22); ; v = 22 + (v-21)%8 {
		if err := bench.SamplePair(ctx, v); err != nil && ctx.Err() == nil {
			log.Print(err)
		}
		select {
		case <-step.C:
		case <-ctx.Done():
			return
		}
	}
}

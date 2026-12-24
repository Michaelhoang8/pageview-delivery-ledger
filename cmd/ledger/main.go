package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/Michaelhoang8/pageview-delivery-ledger/internal/ledger"
)

func main() {
	if err := run(); err != nil {
		raw, _ := json.Marshal(map[string]string{"error": ledger.ErrorCode(err)})
		fmt.Fprintln(os.Stderr, string(raw))
		os.Exit(1)
	}
}
func run() error {
	mode := flag.String("mode", "snapshot", "deliver, recover, snapshot or serve")
	file := flag.String("file", "", "Input .gz for delivery")
	key := flag.String("key", "", "Immutable delivery key")
	end := flag.String("end", "", "UTC end of aggregation interval")
	revision := flag.Uint("expected-revision", 0, "Expected current partition revision")
	state := flag.String("state", "runtime/ledger.bolt", "Owned bbolt ledger path")
	endpoint := flag.String("clickhouse", "http://127.0.0.1:18823", "Local ClickHouse HTTP origin")
	database := flag.String("database", "pageview_lab", "Owned ClickHouse database")
	pause := flag.String("pause-at", "", "Local qualification checkpoint")
	marker := flag.String("marker", "runtime/checkpoint.json", "Local qualification marker")
	listen := flag.String("listen", "127.0.0.1:8857", "Loopback application listener")
	evidence := flag.String("evidence", "evidence", "Retained qualification evidence directory")
	flag.Parse()
	store, err := ledger.Open(*state)
	if err != nil {
		return err
	}
	defer store.Close()
	client, err := ledger.NewClickHouse(*endpoint, *database)
	if err != nil {
		return err
	}
	engine := &ledger.Engine{Store: store, Database: client}
	if *pause != "" {
		valid := map[string]bool{"after_admission": true, "after_stage": true, "after_validation": true, "before_publish": true, "after_publish": true, "after_ledger_publish": true, "after_ack": true}
		if !valid[*pause] {
			return fmt.Errorf("invalid checkpoint")
		}
		engine.Hook = func(phase string, d ledger.Delivery) error {
			if phase != *pause {
				return nil
			}
			if err := os.MkdirAll(filepath.Dir(*marker), 0700); err != nil {
				return err
			}
			raw, _ := json.Marshal(map[string]any{"phase": phase, "delivery": d, "pid": os.Getpid()})
			if err := os.WriteFile(*marker, raw, 0600); err != nil {
				return err
			}
			select {} // Qualification harness kills this owned process explicitly.
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	switch *mode {
	case "serve":
		app, err := ledger.NewServer(engine, client, *listen, *evidence)
		if err != nil {
			return err
		}
		serverCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		workerDone := make(chan struct{})
		go func() { defer close(workerDone); app.Worker(serverCtx) }()
		server := &http.Server{Addr: *listen, Handler: app, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 60 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
		go func() {
			<-serverCtx.Done()
			shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = server.Shutdown(shutdown)
		}()
		fmt.Println("Listening on http://" + *listen)
		err = server.ListenAndServe()
		stop()
		<-workerDone
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case "snapshot":
		deliveries, partitions, audit, err := store.Snapshot()
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"deliveries": deliveries, "partitions": partitions, "audit": audit})
	case "recover":
		results, err := engine.Recover(ctx)
		json.NewEncoder(os.Stdout).Encode(map[string]any{"recovered": results})
		return err
	case "deliver":
		input, err := os.Open(*file)
		if err != nil {
			return err
		}
		defer input.Close()
		payload, err := io.ReadAll(io.LimitReader(input, ledger.MaxCompressedBytes+1))
		if err != nil {
			return err
		}
		if *revision >= 1000 {
			return fmt.Errorf("revision limit")
		}
		result, replay, err := engine.Deliver(ctx, ledger.Request{Key: *key, IntervalEnd: *end, ExpectedRevision: uint32(*revision)}, payload)
		json.NewEncoder(os.Stdout).Encode(map[string]any{"delivery": result, "replayed": replay})
		return err
	default:
		return fmt.Errorf("unknown mode")
	}
}

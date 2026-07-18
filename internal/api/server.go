// Package api exposes Ignite's HTTP surface: liveness/readiness health
// checks (so orchestration or monitoring can quickly verify the cluster is
// converged), desired/actual state introspection, reconciliation history,
// the GitOps webhook receiver, and a minimal Prometheus-compatible metrics
// endpoint.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/persys-dev/persys-ignite/internal/gitctl"
	"github.com/persys-dev/persys-ignite/internal/reconciler"
)

type Server struct {
	Recon      *reconciler.Reconciler
	Addr       string
	TriggerCh  chan struct{}
	startedAt  time.Time
	reconciles atomic.Int64
	failures   atomic.Int64
}

func NewServer(addr string, r *reconciler.Reconciler) *Server {
	return &Server{
		Recon:     r,
		Addr:      addr,
		TriggerCh: make(chan struct{}, 1),
		startedAt: time.Now(),
	}
}

// RecordResult should be called by the reconciler loop after every pass so
// /metrics and /readyz reflect current health.
func (s *Server) RecordResult(success bool) {
	s.reconciles.Add(1)
	if !success {
		s.failures.Add(1)
	}
}

func (s *Server) Handler(webhookSecret string) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		// Liveness: the process is up and serving. Does not depend on
		// convergence state, so it never flaps due to upstream Git/provider
		// issues.
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})

	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		// Readiness: true once at least one reconciliation has completed
		// without error, i.e. the cluster genuinely converged at least once.
		if s.Recon.LastStatus == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("not yet reconciled\n"))
			return
		}
		if len(s.Recon.LastStatus.Errors) > 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("last reconciliation had errors\n"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ready\n"))
	})

	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, s.Recon.LastStatus)
	})

	mux.HandleFunc("/desired", func(w http.ResponseWriter, r *http.Request) {
		var v map[string]any
		ok, err := s.Recon.Store.LoadDesired(&v)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !ok {
			http.Error(w, "no desired state recorded yet", http.StatusNotFound)
			return
		}
		writeJSON(w, v)
	})

	mux.HandleFunc("/actual", func(w http.ResponseWriter, r *http.Request) {
		var v map[string]any
		ok, err := s.Recon.Store.LoadActual(&v)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !ok {
			http.Error(w, "no actual state recorded yet", http.StatusNotFound)
			return
		}
		writeJSON(w, v)
	})

	mux.HandleFunc("/history", func(w http.ResponseWriter, r *http.Request) {
		events, err := s.Recon.Store.History(100)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, events)
	})

	mux.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"service": "persys-ignite"})
	})

	mux.Handle("/webhook", gitctl.WebhookHandler(webhookSecret, func() {
		select {
		case s.TriggerCh <- struct{}{}:
		default:
			slog.Debug("reconciliation already pending, dropping duplicate webhook trigger")
		}
	}))

	mux.HandleFunc("/metrics", s.metricsHandler)

	return mux
}

func (s *Server) metricsHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	uptime := time.Since(s.startedAt).Seconds()
	fmt.Fprintf(w, "# HELP ignite_uptime_seconds Time since the Ignite process started.\n")
	fmt.Fprintf(w, "# TYPE ignite_uptime_seconds gauge\n")
	fmt.Fprintf(w, "ignite_uptime_seconds %f\n", uptime)

	fmt.Fprintf(w, "# HELP ignite_reconcile_total Total reconciliation passes attempted.\n")
	fmt.Fprintf(w, "# TYPE ignite_reconcile_total counter\n")
	fmt.Fprintf(w, "ignite_reconcile_total %d\n", s.reconciles.Load())

	fmt.Fprintf(w, "# HELP ignite_reconcile_errors_total Total reconciliation passes that ended with an error.\n")
	fmt.Fprintf(w, "# TYPE ignite_reconcile_errors_total counter\n")
	fmt.Fprintf(w, "ignite_reconcile_errors_total %d\n", s.failures.Load())

	if s.Recon.LastStatus != nil {
		fmt.Fprintf(w, "# HELP ignite_pool_nodes_ready Number of nodes in Ready state per compute pool.\n")
		fmt.Fprintf(w, "# TYPE ignite_pool_nodes_ready gauge\n")
		for pool, nodes := range s.Recon.LastStatus.Pools {
			ready := 0
			for _, n := range nodes {
				if n.State == "Ready" {
					ready++
				}
			}
			fmt.Fprintf(w, "ignite_pool_nodes_ready{pool=%q} %d\n", pool, ready)
		}
	}
}

// ListenAndServe starts the HTTP server and blocks until ctx is cancelled.
func (s *Server) ListenAndServe(ctx context.Context, webhookSecret string) error {
	srv := &http.Server{
		Addr:              s.Addr,
		Handler:           s.Handler(webhookSecret),
		ReadHeaderTimeout: 5 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		slog.Info("API server listening", "addr", s.Addr)
		errCh <- srv.ListenAndServe()
	}()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

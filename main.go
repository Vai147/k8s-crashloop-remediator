package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Vai147/k8s-crashloop-remediator/controller"
	"github.com/Vai147/k8s-crashloop-remediator/metrics"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

func main() {
	kubeconfig := flag.String("kubeconfig", os.Getenv("KUBECONFIG"), "path to kubeconfig (omit for in-cluster)")
	namespace := flag.String("namespace", "", "namespace to watch (empty = all namespaces)")
	maxRestarts := flag.Int("max-restarts", 3, "max auto-restarts per pod before giving up")
	cooldown := flag.Duration("cooldown", 2*time.Minute, "cooldown period between restarts for the same pod")
	metricsAddr := flag.String("metrics-addr", ":8080", "address to serve /metrics and /healthz")
	flag.Parse()

	// Build Kubernetes client
	var cfg *rest.Config
	var err error
	if *kubeconfig != "" {
		cfg, err = clientcmd.BuildConfigFromFlags("", *kubeconfig)
	} else {
		cfg, err = rest.InClusterConfig()
	}
	if err != nil {
		log.Fatalf("failed to build kubeconfig: %v", err)
	}

	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		log.Fatalf("failed to create kubernetes client: %v", err)
	}

	// Metrics registry
	reg := metrics.NewRegistry()

	// HTTP server: /metrics + /healthz
	mux := http.NewServeMux()
	mux.Handle("/metrics", reg.Handler())
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	})

	srv := &http.Server{Addr: *metricsAddr, Handler: mux}
	go func() {
		log.Printf("serving metrics on %s/metrics  health on %s/healthz", *metricsAddr, *metricsAddr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("metrics server error: %v", err)
		}
	}()

	// Start controller
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ctrl := controller.New(client, reg, controller.Config{
		Namespace:   *namespace,
		MaxRestarts: *maxRestarts,
		Cooldown:    *cooldown,
	})
	go ctrl.Run(ctx)

	// Graceful shutdown on SIGTERM / SIGINT
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGTERM, syscall.SIGINT)
	<-quit
	log.Println("shutdown signal received, stopping controller...")
	cancel()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	srv.Shutdown(shutdownCtx)
	log.Println("shutdown complete")
}

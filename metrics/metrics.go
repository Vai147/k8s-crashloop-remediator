package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Registry holds all Prometheus counters exposed by the controller.
type Registry struct {
	RemediationsTotal prometheus.Counter
	DLQTotal          prometheus.Counter
	ErrorsTotal       prometheus.Counter
	reg               *prometheus.Registry
}

func NewRegistry() *Registry {
	reg := prometheus.NewRegistry()

	remediations := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "crashloop_remediations_total",
		Help: "Total number of CrashLoopBackOff pods successfully remediated (deleted for restart).",
	})
	dlq := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "crashloop_dlq_total",
		Help: "Total pods abandoned after exceeding max-restarts threshold.",
	})
	errors := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "crashloop_errors_total",
		Help: "Total remediation errors (e.g. failed pod deletions).",
	})

	reg.MustRegister(remediations, dlq, errors)

	return &Registry{
		RemediationsTotal: remediations,
		DLQTotal:          dlq,
		ErrorsTotal:       errors,
		reg:               reg,
	}
}

func (r *Registry) Handler() http.Handler {
	return promhttp.HandlerFor(r.reg, promhttp.HandlerOpts{})
}

package controller

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/Vai147/k8s-crashloop-remediator/metrics"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
)

// Config holds tunable controller parameters.
type Config struct {
	Namespace   string
	MaxRestarts int
	Cooldown    time.Duration
}

// podState tracks per-pod remediation history.
type podState struct {
	restarts int
	lastSeen time.Time
}

// Controller watches pods and remediates CrashLoopBackOff events.
type Controller struct {
	client  kubernetes.Interface
	metrics *metrics.Registry
	config  Config

	mu    sync.Mutex
	state map[string]*podState // key: "namespace/name"
}

func New(client kubernetes.Interface, reg *metrics.Registry, cfg Config) *Controller {
	return &Controller{
		client:  client,
		metrics: reg,
		config:  cfg,
		state:   make(map[string]*podState),
	}
}

// Run starts the reconciliation loop. It restarts the watcher on transient errors.
func (c *Controller) Run(ctx context.Context) {
	log.Printf("controller started | namespace=%q maxRestarts=%d cooldown=%s",
		c.config.Namespace, c.config.MaxRestarts, c.config.Cooldown)

	for {
		if err := c.watch(ctx); err != nil {
			if ctx.Err() != nil {
				log.Println("controller stopped")
				return
			}
			log.Printf("watch error: %v — retrying in 5s", err)
			select {
			case <-time.After(5 * time.Second):
			case <-ctx.Done():
				return
			}
		}
	}
}

// watch opens a pod watch stream and processes events until the stream closes or ctx is done.
func (c *Controller) watch(ctx context.Context) error {
	watcher, err := c.client.CoreV1().Pods(c.config.Namespace).Watch(ctx, metav1.ListOptions{})
	if err != nil {
		return err
	}
	defer watcher.Stop()

	for {
		select {
		case event, ok := <-watcher.ResultChan():
			if !ok {
				return nil // stream closed — caller will re-open
			}
			if event.Type == watch.Modified || event.Type == watch.Added {
				pod, ok := event.Object.(*corev1.Pod)
				if !ok {
					continue
				}
				c.reconcile(ctx, pod)
			}
		case <-ctx.Done():
			return nil
		}
	}
}

// reconcile checks if a pod is CrashLooping and remediates it if appropriate.
func (c *Controller) reconcile(ctx context.Context, pod *corev1.Pod) {
	if !isCrashLooping(pod) {
		return
	}

	key := pod.Namespace + "/" + pod.Name

	c.mu.Lock()
	defer c.mu.Unlock()

	state, exists := c.state[key]
	if !exists {
		state = &podState{}
		c.state[key] = state
	}

	// Dead-letter: pod has exceeded max restarts — give up and alert via metric
	if state.restarts >= c.config.MaxRestarts {
		log.Printf("[DLQ] %s has exceeded max restarts (%d) — no further action", key, c.config.MaxRestarts)
		c.metrics.DLQTotal.Inc()
		return
	}

	// Cooldown: avoid hammering a pod that just restarted
	if exists && time.Since(state.lastSeen) < c.config.Cooldown {
		log.Printf("[COOLDOWN] %s is within cooldown window, skipping", key)
		return
	}

	// Remediate: delete the pod — kubelet will recreate it from the ReplicaSet/Deployment
	log.Printf("[REMEDIATING] %s — attempt %d/%d", key, state.restarts+1, c.config.MaxRestarts)
	err := c.client.CoreV1().Pods(pod.Namespace).Delete(ctx, pod.Name, metav1.DeleteOptions{})
	if err != nil {
		log.Printf("[ERROR] failed to delete pod %s: %v", key, err)
		c.metrics.ErrorsTotal.Inc()
		return
	}

	state.restarts++
	state.lastSeen = time.Now()
	c.metrics.RemediationsTotal.Inc()
	log.Printf("[REMEDIATED] %s deleted (attempt %d/%d)", key, state.restarts, c.config.MaxRestarts)
}

// isCrashLooping returns true if any container in the pod is in CrashLoopBackOff.
func isCrashLooping(pod *corev1.Pod) bool {
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.State.Waiting != nil && cs.State.Waiting.Reason == "CrashLoopBackOff" {
			return true
		}
	}
	return false
}

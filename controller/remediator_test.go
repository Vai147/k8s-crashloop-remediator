package controller

import (
	"context"
	"testing"
	"time"

	"github.com/Vai147/k8s-crashloop-remediator/metrics"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func newCrashingPod(name, namespace string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{
				{
					State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{
							Reason: "CrashLoopBackOff",
						},
					},
				},
			},
		},
	}
}

func newHealthyPod(name, namespace string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{
				{State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
			},
		},
	}
}

func newController(client *fake.Clientset, maxRestarts int, cooldown time.Duration) *Controller {
	reg := metrics.NewRegistry()
	return New(client, reg, Config{
		Namespace:   "default",
		MaxRestarts: maxRestarts,
		Cooldown:    cooldown,
	})
}

// TestRemediatesCrashingPod verifies that a CrashLoopBackOff pod gets deleted.
func TestRemediatesCrashingPod(t *testing.T) {
	pod := newCrashingPod("bad-pod", "default")
	client := fake.NewSimpleClientset(pod)
	ctrl := newController(client, 3, 0)

	ctrl.reconcile(context.Background(), pod)

	pods, err := client.CoreV1().Pods("default").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(pods.Items) != 0 {
		t.Errorf("expected pod to be deleted, got %d pods", len(pods.Items))
	}
}

// TestHealthyPodIsIgnored verifies that a healthy pod is not touched.
func TestHealthyPodIsIgnored(t *testing.T) {
	pod := newHealthyPod("good-pod", "default")
	client := fake.NewSimpleClientset(pod)
	ctrl := newController(client, 3, 0)

	ctrl.reconcile(context.Background(), pod)

	pods, err := client.CoreV1().Pods("default").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(pods.Items) != 1 {
		t.Errorf("expected healthy pod to remain, got %d pods", len(pods.Items))
	}
}

// TestCooldownPreventsDoubleRemediation verifies the cooldown window is respected.
func TestCooldownPreventsDoubleRemediation(t *testing.T) {
	pod := newCrashingPod("bad-pod", "default")
	client := fake.NewSimpleClientset(pod)
	ctrl := newController(client, 3, 10*time.Minute)

	// First remediation — should delete
	ctrl.reconcile(context.Background(), pod)

	// Re-add the pod (simulating kubelet recreating it)
	client.CoreV1().Pods("default").Create(context.Background(), pod, metav1.CreateOptions{})

	// Second reconcile within cooldown — should NOT delete
	ctrl.reconcile(context.Background(), pod)

	pods, err := client.CoreV1().Pods("default").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(pods.Items) != 1 {
		t.Errorf("expected pod to survive cooldown, got %d pods", len(pods.Items))
	}
}

// TestMaxRestartsMovesToDLQ verifies pods are abandoned after max restarts.
func TestMaxRestartsMovesToDLQ(t *testing.T) {
	pod := newCrashingPod("bad-pod", "default")
	client := fake.NewSimpleClientset(pod)
	ctrl := newController(client, 2, 0) // maxRestarts = 2

	// Exhaust restarts
	ctrl.reconcile(context.Background(), pod)
	client.CoreV1().Pods("default").Create(context.Background(), pod, metav1.CreateOptions{})
	ctrl.reconcile(context.Background(), pod)
	client.CoreV1().Pods("default").Create(context.Background(), pod, metav1.CreateOptions{})

	// This reconcile should be a DLQ no-op
	ctrl.reconcile(context.Background(), pod)

	pods, err := client.CoreV1().Pods("default").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Pod should still be alive — controller gave up
	if len(pods.Items) != 1 {
		t.Errorf("expected DLQ pod to remain alive, got %d pods", len(pods.Items))
	}
}

package kube

import (
	"context"
	"slices"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
)

func webhookConfig(kind, name string, namespaces ...string) *unstructured.Unstructured {
	hooks := []any{}
	for _, ns := range namespaces {
		cc := map[string]any{"url": "https://example.com"}
		if ns != "" {
			cc = map[string]any{"service": map[string]any{"name": "svc", "namespace": ns}}
		}
		hooks = append(hooks, map[string]any{"name": name + ".example.com", "clientConfig": cc})
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "admissionregistration.k8s.io/v1", "kind": kind,
		"metadata": map[string]any{"name": name}, "webhooks": hooks,
	}}
}

func TestDeleteWebhooksFor(t *testing.T) {
	scheme := runtime.NewScheme()
	c := &Client{dyn: dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme, map[schema.GroupVersionResource]string{
		webhookGVRs[0]: "ValidatingWebhookConfigurationList",
		webhookGVRs[1]: "MutatingWebhookConfigurationList",
	},
		webhookConfig("ValidatingWebhookConfiguration", "kyverno-ttl", "kyverno"),
		webhookConfig("ValidatingWebhookConfiguration", "mixed", "other", "kyverno"),
		webhookConfig("ValidatingWebhookConfiguration", "cert-manager", "cert-manager"),
		webhookConfig("ValidatingWebhookConfiguration", "by-url", ""),
		webhookConfig("MutatingWebhookConfiguration", "kyverno-mutate", "kyverno"),
	)}
	ctx := context.Background()
	deleted, err := c.DeleteWebhooksFor(ctx, "kyverno")
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(deleted)
	if !slices.Equal(deleted, []string{"kyverno-mutate", "kyverno-ttl", "mixed"}) {
		t.Errorf("deleted = %v", deleted)
	}
	left, _ := c.dyn.Resource(webhookGVRs[0]).List(ctx, metav1.ListOptions{})
	var names []string
	for _, o := range left.Items {
		names = append(names, o.GetName())
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"by-url", "cert-manager"}) {
		t.Errorf("left = %v", names)
	}
}

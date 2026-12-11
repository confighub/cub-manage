// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package rbac

import (
	"reflect"
	"testing"

	"sigs.k8s.io/yaml"
)

func objectRes(t *testing.T, cluster, unit, doc string) FleetResource {
	t.Helper()
	var m map[string]any
	if err := yaml.Unmarshal([]byte(doc), &m); err != nil {
		t.Fatal(err)
	}
	return FleetResource{Origin: ResourceOrigin{Cluster: cluster, Space: "s-" + cluster, UnitSlug: unit}, Doc: m}
}

const grafanaYAML = `apiVersion: apps/v1
kind: Deployment
metadata: {name: grafana, namespace: monitoring}
spec:
  template:
    spec:
      containers:
      - name: grafana
        image: grafana/grafana:11.0.0
      - name: grafana-sc-datasources
        image: quay.io/kiwigrid/k8s-sidecar:1.27.4
        env:
        - {name: LABEL, value: grafana_datasource}
        - {name: LABEL_VALUE, value: "1"}
        - {name: NAMESPACE, value: ALL}
        - {name: RESOURCE, value: both}
      - name: grafana-sc-dashboard
        image: quay.io/kiwigrid/k8s-sidecar:1.27.4
        env:
        - {name: LABEL, value: grafana_dashboard}
`

// A Secret an ExternalSecret creates, with the label Grafana's datasource sidecar
// finds, is listed and read, though only the ExternalSecret is in ConfigHub.
func TestBuildObjectsFollowsGeneratedSecrets(t *testing.T) {
	resources := []FleetResource{
		objectRes(t, "eu-2", "grafana", grafanaYAML),
		objectRes(t, "eu-2", "loki-datasource", `apiVersion: external-secrets.io/v1beta1
kind: ExternalSecret
metadata: {name: loki-datasource, namespace: audit}
spec:
  target:
    template:
      metadata:
        labels: {grafana_datasource: "1"}
`),
		objectRes(t, "eu-2", "web", `apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: shop}
spec:
  template:
    spec:
      volumes:
      - name: tls
        secret: {secretName: web-tls}
      containers:
      - name: app
        image: web:1
        envFrom:
        - configMapRef: {name: web-config}
`),
		objectRes(t, "eu-2", "web-tls", `apiVersion: cert-manager.io/v1
kind: Certificate
metadata: {name: web, namespace: shop}
spec:
  secretName: web-tls
  secretTemplate:
    labels: {team: web}
`),
		objectRes(t, "eu-2", "web-config", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: web-config, namespace: shop}\n"),
		objectRes(t, "eu-2", "dashboards", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: shop-dashboard, namespace: monitoring, labels: {grafana_dashboard: \"1\"}}\n"),
		// The dashboard sidecar finds ConfigMaps only, in its own namespace.
		objectRes(t, "eu-2", "creds", "apiVersion: v1\nkind: Secret\nmetadata: {name: dash-creds, namespace: monitoring, labels: {grafana_dashboard: \"1\"}}\n"),
		objectRes(t, "eu-2", "sealed", `apiVersion: bitnami.com/v1alpha1
kind: SealedSecret
metadata: {name: db, namespace: shop}
spec:
  template:
    metadata:
      labels: {app: db}
`),
		// Another cluster's datasource is not read by this cluster's Grafana.
		objectRes(t, "us-1", "loki-datasource", "apiVersion: v1\nkind: Secret\nmetadata: {name: loki, namespace: audit, labels: {grafana_datasource: \"1\"}}\n"),
	}
	canonical := objectRes(t, "None", "base", "apiVersion: v1\nkind: Secret\nmetadata: {name: base, namespace: shop}\n")
	canonical.Origin.Canonical = true
	resources = append(resources, canonical)

	got := map[string]Object{}
	for _, o := range BuildObjects(resources) {
		got[o.Cluster+" "+o.Kind+" "+o.Namespace+"/"+o.Name] = o
	}
	grafana := func(container, label string) Reader {
		return Reader{Kind: "Deployment", Namespace: "monitoring", Name: "grafana", Container: container, Label: label, Space: "s-eu-2", Unit: "grafana"}
	}
	web := Reader{Kind: "Deployment", Namespace: "shop", Name: "web", Space: "s-eu-2", Unit: "web"}
	want := map[string]struct {
		createdBy string
		readBy    []Reader
	}{
		"eu-2 Secret audit/loki-datasource":        {"ExternalSecret audit/loki-datasource", []Reader{grafana("grafana-sc-datasources", "grafana_datasource=1")}},
		"eu-2 Secret shop/web-tls":                 {"Certificate shop/web", []Reader{web}},
		"eu-2 ConfigMap shop/web-config":           {"", []Reader{web}},
		"eu-2 ConfigMap monitoring/shop-dashboard": {"", []Reader{grafana("grafana-sc-dashboard", "grafana_dashboard")}},
		"eu-2 Secret monitoring/dash-creds":        {"", nil},
		"eu-2 Secret shop/db":                      {"SealedSecret shop/db", nil},
		"us-1 Secret audit/loki":                   {"", nil},
	}
	if len(got) != len(want) {
		t.Errorf("got %d objects, want %d: %v", len(got), len(want), got)
	}
	for key, w := range want {
		o, ok := got[key]
		if !ok {
			t.Errorf("missing %s", key)
			continue
		}
		if o.CreatedBy != w.createdBy || !reflect.DeepEqual(o.ReadBy, w.readBy) {
			t.Errorf("%s: created by %q, read by %+v; want %q, %+v", key, o.CreatedBy, o.ReadBy, w.createdBy, w.readBy)
		}
	}
	if l := got["eu-2 Secret audit/loki-datasource"].Labels; l["grafana_datasource"] != "1" {
		t.Errorf("the generated Secret's labels are %v", l)
	}
}

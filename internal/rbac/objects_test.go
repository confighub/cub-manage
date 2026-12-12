// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package rbac

import (
	"reflect"
	"strings"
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

// What a ServiceAccount's access serves is what its own workloads look for, in
// their own cluster, whether or not there is anything to find.
func TestBuildUses(t *testing.T) {
	workload := func(cluster, serviceAccount string) FleetResource {
		r := objectRes(t, cluster, "grafana", grafanaYAML)
		podSpec := r.Doc.(map[string]any)["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
		podSpec["serviceAccountName"] = serviceAccount
		return r
	}
	resources := []FleetResource{
		workload("eu-2", "grafana"),
		workload("us-1", "grafana"),
		workload("dev", "other"),
		objectRes(t, "us-1", "app", `apiVersion: apps/v1
kind: Deployment
metadata: {name: app, namespace: monitoring}
spec: {template: {spec: {serviceAccount: grafana, containers: [{name: app, image: "app:1"}]}}}
`),
		objectRes(t, "eu-2", "loki", `apiVersion: external-secrets.io/v1
kind: ExternalSecret
metadata: {name: loki, namespace: audit}
spec: {target: {template: {metadata: {labels: {grafana_datasource: "1"}}}}}
`),
		objectRes(t, "eu-2", "dashboards", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: shop, namespace: monitoring, labels: {grafana_dashboard: \"1\"}}\n"),
		// The dashboard sidecar looks in its own namespace only.
		objectRes(t, "eu-2", "elsewhere", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: shop, namespace: shop, labels: {grafana_dashboard: \"1\"}}\n"),
	}
	var got []string
	for _, u := range BuildUses(resources, "monitoring", "grafana") {
		line := strings.Join([]string{u.Cluster, u.Workload, u.Container, u.Kind, u.Label, u.Setting, strings.Join(u.Namespaces, ",")}, "|")
		for _, o := range u.Finds {
			line += "|" + o.Namespace + "/" + o.Name + " " + o.CreatedBy
		}
		got = append(got, line)
	}
	want := []string{
		"eu-2|Deployment monitoring/grafana|grafana-sc-datasources|Secret|grafana_datasource=1|RESOURCE=both|ALL|audit/loki ExternalSecret audit/loki",
		"eu-2|Deployment monitoring/grafana|grafana-sc-datasources|ConfigMap|grafana_datasource=1|RESOURCE=both|ALL",
		"eu-2|Deployment monitoring/grafana|grafana-sc-dashboard|ConfigMap|grafana_dashboard||monitoring|monitoring/shop ",
		"us-1|Deployment monitoring/app|||||",
		"us-1|Deployment monitoring/grafana|grafana-sc-datasources|Secret|grafana_datasource=1|RESOURCE=both|ALL",
		"us-1|Deployment monitoring/grafana|grafana-sc-datasources|ConfigMap|grafana_datasource=1|RESOURCE=both|ALL",
		"us-1|Deployment monitoring/grafana|grafana-sc-dashboard|ConfigMap|grafana_dashboard||monitoring",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	if uses := BuildUses(resources, "shop", "grafana"); len(uses) != 0 {
		t.Errorf("a ServiceAccount of another namespace has uses: %+v", uses)
	}
}

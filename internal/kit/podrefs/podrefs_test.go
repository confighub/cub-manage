// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package podrefs

import (
	"reflect"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestNamedAndDiscovered(t *testing.T) {
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(`kind: CronJob
spec:
  jobTemplate:
    spec:
      template:
        spec:
          volumes:
          - {name: a, secret: {secretName: tls}}
          - {name: b, configMap: {name: settings}}
          - name: c
            projected:
              sources:
              - secret: {name: token}
              - configMap: {name: ca}
          initContainers:
          - name: init
            envFrom:
            - secretRef: {name: db}
          containers:
          - name: app
            env:
            - name: KEY
              valueFrom: {secretKeyRef: {name: api, key: k}}
            - name: MODE
              valueFrom: {configMapKeyRef: {name: settings, key: mode}}
          - name: sc
            image: registry.example.com/kiwigrid/k8s-sidecar@sha256:abc
            env:
            - {name: LABEL, value: grafana_datasource}
            - {name: RESOURCE, value: secret}
            - {name: NAMESPACE, value: "monitoring, audit"}
`), &doc); err != nil {
		t.Fatal(err)
	}
	spec := Spec("CronJob", doc)
	got := NamedIn(spec)
	want := Named{ConfigMaps: []string{"settings", "ca"}, Secrets: []string{"tls", "token", "db", "api"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("named: got %+v, want %+v", got, want)
	}
	ds := Discoveries(spec)
	if len(ds) != 1 {
		t.Fatalf("discoveries: %+v", ds)
	}
	d := ds[0]
	if d.ConfigMaps || !d.Secrets || d.Selector() != "grafana_datasource" || !reflect.DeepEqual(d.Namespaces, []string{"monitoring", "audit"}) {
		t.Errorf("discovery %+v", d)
	}
	if !d.Finds(map[string]string{"grafana_datasource": "x"}, "audit", "monitoring") || d.Finds(map[string]string{"grafana_datasource": "x"}, "shop", "monitoring") {
		t.Error("Finds ignores the namespaces the sidecar watches")
	}
	if Spec("Service", doc) != nil {
		t.Error("a Service has no pod spec")
	}
}

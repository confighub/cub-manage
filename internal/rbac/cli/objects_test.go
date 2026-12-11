// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

import (
	"testing"

	"github.com/confighub/cub-manage/internal/rbac"
)

func TestObjectFilter(t *testing.T) {
	o := rbac.Object{Kind: "Secret", Name: "loki", Labels: map[string]string{"grafana_datasource": "1", "team": "obs"}}
	for _, tc := range []struct {
		f    objectFilter
		want bool
	}{
		{objectFilter{labels: []string{"grafana_datasource"}}, true},
		{objectFilter{labels: []string{"grafana_datasource=1", "team=obs"}}, true},
		{objectFilter{labels: []string{"grafana_datasource=0"}}, false},
		{objectFilter{kind: "configmap"}, false},
		{objectFilter{kind: "secret", unread: true}, true},
		{objectFilter{unread: true, labels: []string{"team"}, name: "other"}, false},
	} {
		if got := tc.f.keep(o); got != tc.want {
			t.Errorf("%+v: got %v, want %v", tc.f, got, tc.want)
		}
	}
}

// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

import (
	"strings"
	"testing"

	"github.com/confighub/cub-manage/internal/celrule/celruletest"
)

// A binding's role is a Role in its namespace or a ClusterRole on its cluster, or one of the
// ClusterRoles Kubernetes ships.
func TestBindingRoleExists(t *testing.T) {
	check := celruletest.Check(t, Pack, "rbac-binding-role-exists")
	onCluster := map[string]any{"TargetID": "4d6b2a1e-0000-4000-8000-000000000001"}
	binding := func(kind, roleKind, role string) string {
		return "apiVersion: rbac.authorization.k8s.io/v1\nkind: " + kind + "\nmetadata:\n  name: b\n  namespace: shop\n" +
			"roleRef: {apiGroup: rbac.authorization.k8s.io, kind: " + roleKind + ", name: " + role + "}\n" +
			"subjects:\n  - {kind: ServiceAccount, name: web, namespace: shop}\n"
	}
	role := func(kind, namespace, name string) string {
		return "apiVersion: rbac.authorization.k8s.io/v1\nkind: " + kind + "\nmetadata:\n  name: " + name + "\n  namespace: " + namespace + "\n"
	}
	roles := celruletest.Other{"roles": {role("Role", "shop", "reader"), role("ClusterRole", "", "auditor")}}

	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil, roles, check, binding("RoleBinding", "Role", "reader")))
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil, roles, check, binding("RoleBinding", "ClusterRole", "auditor")))
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil, roles, check, binding("ClusterRoleBinding", "ClusterRole", "view")))
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil, roles, check, binding("ClusterRoleBinding", "ClusterRole", "system:auth-delegator")))

	result := celruletest.EvalCheckOther(t, onCluster, nil, roles, check, binding("RoleBinding", "Role", "writer"))
	celruletest.Expect(t, result, "roleRef.name")
	celruletest.ExpectResource(t, result, "shop/b", "rbac.authorization.k8s.io/v1/RoleBinding")
	// A Role in another namespace, or a ClusterRole named as a Role, is not the one named.
	billing := celruletest.Other{"roles": {role("Role", "billing", "reader"), role("ClusterRole", "", "reader")}}
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil, billing, check, binding("RoleBinding", "Role", "reader")), "roleRef.name")
	celruletest.Expect(t, celruletest.EvalCheckOther(t, map[string]any{}, nil, nil, check, binding("RoleBinding", "Role", "writer")))

	// A Role the API server creates in kube-system is bound there, but not in another namespace.
	reader := binding("RoleBinding", "Role", "extension-apiserver-authentication-reader")
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil, nil, check, strings.Replace(reader, "namespace: shop", "namespace: kube-system", 1)))
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil, nil, check, reader), "roleRef.name")
	// A built-in ClusterRole's name as a Role is not built in.
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil, nil, check, binding("RoleBinding", "Role", "admin")), "roleRef.name")

	// A check that read no roles says so, since a Space whose Triggers were refreshed before its
	// Units were added reads none of them.
	result = celruletest.EvalCheckOther(t, onCluster, nil, nil, check, binding("RoleBinding", "Role", "writer"))
	if len(result.Details) != 1 || !strings.Contains(result.Details[0], "the check found no Roles or ClusterRoles on the cluster") {
		t.Errorf("details = %q, want one saying the check read no roles", result.Details)
	}

	// A Role in the binding's own Unit is on the cluster, whether or not the Space's selection
	// holds the Unit yet.
	celruletest.Expect(t, celruletest.EvalCheckBeside(t, onCluster, nil, nil,
		[]string{role("Role", "shop", "writer")}, check, binding("RoleBinding", "Role", "writer")))
}

// A ClusterRole that can read Secrets fails only where a ClusterRoleBinding grants it, which lets
// its holders read the Secrets of every namespace.
func TestSecretsClusterWide(t *testing.T) {
	check := celruletest.Check(t, Pack, "rbac-secrets-cluster-wide")
	onCluster := map[string]any{"TargetID": "4d6b2a1e-0000-4000-8000-000000000001"}
	role := func(rules string) string {
		return "apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata:\n  name: grafana-clusterrole\nrules:\n" + rules
	}
	binding := func(kind, name, role string) string {
		return "apiVersion: rbac.authorization.k8s.io/v1\nkind: " + kind + "\nmetadata:\n  name: " + name + "\n  namespace: monitoring\n" +
			"roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: " + role + "}\n" +
			"subjects:\n  - {kind: ServiceAccount, name: grafana, namespace: monitoring}\n"
	}
	grafana := role("  - apiGroups: ['']\n    resources: [configmaps, secrets]\n    verbs: [get, watch, list]\n")
	bound := celruletest.Other{"clusterRoleBindings": {binding("ClusterRoleBinding", "grafana-clusterrolebinding", "grafana-clusterrole")}}

	// Bound cluster-wide by a binding on the cluster, or one in the same Unit with no Target.
	result := celruletest.EvalCheckOther(t, onCluster, nil, bound, check, grafana)
	celruletest.Expect(t, result, "rules.0.resources")
	if len(result.Details) == 0 || !strings.Contains(strings.Join(result.Details, " "), "grafana-clusterrolebinding") {
		t.Errorf("the failure should name the binding: %q", result.Details)
	}
	celruletest.Expect(t, celruletest.EvalCheckBeside(t, map[string]any{}, nil, nil,
		[]string{binding("ClusterRoleBinding", "grafana-clusterrolebinding", "grafana-clusterrole")}, check, grafana), "rules.0.resources")

	// get on every resource of every API group reaches Secrets too.
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil, bound, check,
		role("  - apiGroups: [apps]\n    resources: [deployments]\n    verbs: [get]\n  - apiGroups: ['*']\n    resources: ['*']\n    verbs: [get]\n")), "rules.1.resources")

	// Unbound, bound only by a RoleBinding, or bound by a binding naming another role: it reaches
	// no Secret, or only those of the binding's namespace, which rbac-secrets-access warns on.
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil, nil, check, grafana))
	celruletest.Expect(t, celruletest.EvalCheckBeside(t, onCluster, nil, nil,
		[]string{binding("RoleBinding", "grafana", "grafana-clusterrole")}, check, grafana))
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil,
		celruletest.Other{"clusterRoleBindings": {binding("ClusterRoleBinding", "other", "view")}}, check, grafana))

	// Rules that read named Secrets only, write without reading, read a resource named secrets
	// in another API group, or read no Secrets pass.
	for _, rules := range []string{
		"  - apiGroups: ['']\n    resources: [secrets]\n    resourceNames: [grafana-admin]\n    verbs: [get]\n",
		"  - apiGroups: ['']\n    resources: [secrets]\n    verbs: [create, delete]\n",
		"  - apiGroups: [example.com]\n    resources: [secrets]\n    verbs: [list]\n",
		"  - apiGroups: ['']\n    resources: [configmaps]\n    verbs: [get, watch, list]\n",
	} {
		celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil, bound, check, role(rules)))
	}
}

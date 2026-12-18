// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

import (
	"strings"
	"testing"

	"github.com/confighub/cub-manage/internal/celrule/celruletest"
)

func TestUniqueIngressHost(t *testing.T) {
	check := celruletest.Check(t, exposurePack, "unique-ingress-host")
	ingress := func(namespace, name, host, path string) string {
		return "apiVersion: networking.k8s.io/v1\nkind: Ingress\nmetadata:\n  name: " + name + "\n  namespace: " + namespace + "\nspec:\n  rules:\n" +
			"    - host: " + host + "\n      http:\n        paths:\n          - path: " + path + "\n            pathType: Prefix\n" +
			"            backend: {service: {name: web, port: {number: 80}}}\n"
	}
	shop := ingress("shop", "shop", "shop.example.com", "/api")
	// The Unit's own Ingress is among those passed, and does not clash with itself.
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil, celruletest.Other{"routes": {shop}}, check, shop))
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil, celruletest.Other{"routes": {
		shop, ingress("billing", "pay", "shop.example.com", "/pay"), ingress("billing", "api", "api.example.com", "/api"),
	}}, check, shop))

	result := celruletest.EvalCheckOther(t, onCluster, nil, celruletest.Other{"routes": {
		shop, ingress("billing", "legacy", "shop.example.com", "/api"),
	}}, check, shop)
	celruletest.Expect(t, result, "spec.rules.0.http.paths.0.path")
	if len(result.Details) != 1 || !strings.Contains(result.Details[0], "Ingress billing/legacy") {
		t.Errorf("details = %q, want one naming Ingress billing/legacy", result.Details)
	}
	celruletest.Expect(t, celruletest.EvalCheckOther(t, map[string]any{}, nil, celruletest.Other{"routes": {
		shop, ingress("billing", "legacy", "shop.example.com", "/api"),
	}}, check, shop))
}

// Two Traefik IngressRoutes conflict when a route of each matches a host and path in common, on
// an entry point they share, however their rules are written, as long as the rules are made of
// Host, Path and PathPrefix alone.
func TestUniqueIngressRouteHost(t *testing.T) {
	check := celruletest.Check(t, exposurePack, "unique-ingress-host")
	route := func(namespace, name, entryPoints, match string) string {
		doc := "apiVersion: traefik.io/v1alpha1\nkind: IngressRoute\nmetadata:\n  name: " + name + "\n  namespace: " + namespace + "\nspec:\n"
		if entryPoints != "" {
			doc += "  entryPoints: " + entryPoints + "\n"
		}
		return doc + "  routes:\n    - kind: Rule\n      match: '" + match + "'\n      services: [{name: web, port: 80}]\n"
	}
	shop := route("shop", "shop", "[websecure]", "Host(`shop.example.com`) && PathPrefix(`/api`)")
	conflicts := func(other string) celruletest.Result {
		return celruletest.EvalCheckOther(t, onCluster, nil, celruletest.Other{"routes": {shop, other}}, check, shop)
	}

	result := conflicts(route("billing", "legacy", "[websecure]", "PathPrefix(`/api`) && Host(`shop.example.com`)"))
	celruletest.Expect(t, result, "spec.routes.0.match")
	if len(result.Details) != 1 || !strings.Contains(result.Details[0], "IngressRoute billing/legacy") {
		t.Errorf("details = %q, want one naming IngressRoute billing/legacy", result.Details)
	}
	// Traefik v2's several arguments, quotes, and an IngressRoute on every entry point.
	celruletest.Expect(t, conflicts(route("billing", "legacy", "", `Host("a.example.com", "shop.example.com") && PathPrefix("/api")`)),
		"spec.routes.0.match")
	// Another entry point, host or path, or an exact Path for a prefix, is no conflict.
	celruletest.Expect(t, conflicts(route("billing", "legacy", "[web]", "Host(`shop.example.com`) && PathPrefix(`/api`)")))
	celruletest.Expect(t, conflicts(route("billing", "legacy", "[websecure]", "Host(`pay.example.com`) && PathPrefix(`/api`)")))
	celruletest.Expect(t, conflicts(route("billing", "legacy", "[websecure]", "Host(`shop.example.com`) && Path(`/api`)")))
	// A rule matching more than a host and path can split the traffic, so it is not compared.
	celruletest.Expect(t, conflicts(route("billing", "legacy", "[websecure]", "Host(`shop.example.com`) && PathPrefix(`/api`) && Header(`X-Canary`, `true`)")))
	celruletest.Expect(t, conflicts(route("billing", "legacy", "[websecure]", "Host(`shop.example.com`) || Host(`pay.example.com`)")))
	// A rule naming no path matches every path, as PathPrefix(`/`) does.
	root := route("shop", "shop", "[websecure]", "Host(`shop.example.com`)")
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, nil, celruletest.Other{"routes": {
		root, route("billing", "legacy", "[websecure]", "Host(`shop.example.com`) && PathPrefix(`/`)"),
	}}, check, root), "spec.routes.0.match")
	// An Ingress is not compared with an IngressRoute.
	ingress := "apiVersion: networking.k8s.io/v1\nkind: Ingress\nmetadata:\n  name: legacy\n  namespace: billing\nspec:\n  rules:\n" +
		"    - host: shop.example.com\n      http:\n        paths:\n          - path: /api\n            pathType: Prefix\n" +
		"            backend: {service: {name: web, port: {number: 80}}}\n"
	celruletest.Expect(t, conflicts(ingress))
	celruletest.Expect(t, celruletest.EvalCheckOther(t, map[string]any{}, nil, nil, check, shop))
}

// An IngressRoute on the HTTPS entry point passes when, for each host it names, an IngressRoute
// on the HTTP entry point names the host and uses a Middleware redirecting to https, in another
// Unit on the cluster or in its own.
func TestTraefikHTTPSRedirect(t *testing.T) {
	check := celruletest.Check(t, exposurePack, "traefik-https-redirect")
	route := func(namespace, name, entryPoints, match, middlewares string) string {
		doc := "apiVersion: traefik.io/v1alpha1\nkind: IngressRoute\nmetadata:\n  name: " + name + "\n  namespace: " + namespace + "\nspec:\n"
		if entryPoints != "" {
			doc += "  entryPoints: " + entryPoints + "\n"
		}
		doc += "  routes:\n    - kind: Rule\n      match: '" + match + "'\n      services: [{name: web, port: 80}]\n"
		if middlewares != "" {
			doc += "      middlewares: " + middlewares + "\n"
		}
		return doc
	}
	middleware := func(namespace, name, scheme string) string {
		return "apiVersion: traefik.io/v1alpha1\nkind: Middleware\nmetadata:\n  name: " + name + "\n  namespace: " + namespace +
			"\nspec:\n  redirectScheme:\n    scheme: " + scheme + "\n    permanent: true\n"
	}
	toHTTPS := middleware("traefik", "redirect-https", "https")
	shop := route("shop", "shop", "[websecure]", "Host(`shop.example.com`)", "")
	redirect := route("shop", "shop-http", "[web]", "Host(`shop.example.com`)", "[{name: redirect-https, namespace: traefik}]")
	eval := func(resource string, routes, middlewares []string) celruletest.Result {
		return celruletest.EvalCheckOther(t, onCluster, nil, celruletest.Other{"ingressroutes": routes, "middlewares": middlewares}, check, resource)
	}

	celruletest.Expect(t, eval(shop, []string{shop, redirect}, []string{toHTTPS}))
	// The redirect and its Middleware may be in the route's own Unit.
	celruletest.Expect(t, celruletest.EvalCheckBeside(t, onCluster, nil, nil, []string{redirect, toHTTPS}, check, shop))

	result := eval(shop, []string{shop}, []string{toHTTPS})
	celruletest.Expect(t, result, "spec.routes.0.match")
	if len(result.Details) != 1 || !strings.Contains(result.Details[0], "serves shop.example.com on the websecure entry point") {
		t.Errorf("details = %q, want one naming shop.example.com", result.Details)
	}
	// A Middleware that is not an https redirect, one in another namespace than the route names,
	// and a redirect on another entry point or for another host, do not redirect the host.
	celruletest.Expect(t, eval(shop, []string{shop, redirect}, []string{middleware("traefik", "redirect-https", "http")}), "spec.routes.0.match")
	celruletest.Expect(t, eval(shop, []string{shop, route("shop", "shop-http", "[web]", "Host(`shop.example.com`)", "[{name: redirect-https}]")},
		[]string{toHTTPS}), "spec.routes.0.match")
	celruletest.Expect(t, eval(shop, []string{shop, route("shop", "shop-http", "[metrics]", "Host(`shop.example.com`)", "[{name: redirect-https, namespace: traefik}]")},
		[]string{toHTTPS}), "spec.routes.0.match")
	celruletest.Expect(t, eval(shop, []string{shop, route("shop", "shop-http", "[web]", "Host(`pay.example.com`)", "[{name: redirect-https, namespace: traefik}]")},
		[]string{toHTTPS}), "spec.routes.0.match")
	// A Middleware named without a namespace is in the namespace of the IngressRoute naming it, and
	// an IngressRoute naming no entry points is on the HTTP one too.
	celruletest.Expect(t, eval(shop, []string{shop, route("traefik", "shop-http", "", "Host(`shop.example.com`)", "[{name: redirect-https}]")},
		[]string{toHTTPS}))

	// Each host is redirected on its own: only the one that is not is named. Traefik v2's several
	// arguments and quotes, and rules combining matchers, name hosts too; HostRegexp does not.
	both := route("shop", "shop", "[websecure]", `Host("shop.example.com", "pay.example.com") && PathPrefix("/")`, "")
	result = eval(both, []string{both, redirect}, []string{toHTTPS})
	celruletest.Expect(t, result, "spec.routes.0.match")
	if len(result.Details) != 1 || !strings.Contains(result.Details[0], "serves pay.example.com on") {
		t.Errorf("details = %q, want one naming pay.example.com alone", result.Details)
	}
	either := route("shop", "shop", "[websecure]", "Host(`shop.example.com`) || Host(`pay.example.com`)", "")
	celruletest.Expect(t, eval(either, []string{either, redirect, route("shop", "pay-http", "[web]", "Host(`pay.example.com`) && PathPrefix(`/`)",
		"[{name: redirect-https, namespace: traefik}]")}, []string{toHTTPS}))
	regexp := route("shop", "shop", "[websecure]", "HostRegexp(`^.+\\.example\\.com$`)", "")
	celruletest.Expect(t, eval(regexp, []string{regexp}, nil))

	// A route on the HTTP entry point alone, or naming no entry points, is not checked.
	plain := route("shop", "shop", "[web]", "Host(`shop.example.com`)", "")
	celruletest.Expect(t, eval(plain, []string{plain}, nil))
	everywhere := route("shop", "shop", "", "Host(`shop.example.com`)", "")
	celruletest.Expect(t, eval(everywhere, []string{everywhere}, nil))

	// The entry points are parameters, for a Traefik that names its own.
	custom := map[string]string{"https-entry-point": "https", "http-entry-point": "http"}
	customShop := route("shop", "shop", "[https]", "Host(`shop.example.com`)", "")
	customRedirect := route("shop", "shop-http", "[http]", "Host(`shop.example.com`)", "[{name: redirect-https, namespace: traefik}]")
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, custom, celruletest.Other{"ingressroutes": {customShop}, "middlewares": {toHTTPS}},
		check, customShop), "spec.routes.0.match")
	celruletest.Expect(t, celruletest.EvalCheckOther(t, onCluster, custom, celruletest.Other{"ingressroutes": {customShop, customRedirect}, "middlewares": {toHTTPS}},
		check, customShop))

	// A Unit with no Target is on no known cluster.
	celruletest.Expect(t, celruletest.EvalCheckOther(t, map[string]any{}, nil, nil, check, shop))
}

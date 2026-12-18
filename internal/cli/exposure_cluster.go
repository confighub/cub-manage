// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

package cli

import (
	"strconv"

	"github.com/confighub/sdk/managerkit/guardrails"

	"github.com/confighub/cub-manage/internal/celrule"
)

// otherRoutes are the Ingresses and Traefik IngressRoutes on a route's cluster, which
// unique-ingress-host reads.
var otherRoutes = guardrails.OtherData{Key: "routes", ResourceTypes: concat(ingressTypes, traefikRouteTypes)}

// sameResource: o is r, as the Unit's own resources are passed among the others.
const sameResource = "(o.metadata.name == r.metadata.name && o.kind == r.kind && " +
	"(o.?metadata.?namespace.orValue('') == r.?metadata.?namespace.orValue('')))"

// ingressConflicts fails each path of an Ingress rule whose host and path another Ingress on the
// cluster claims too. A rule naming no host takes every host, which ingress-host warns on, and is
// not compared. A path with none is /.
var ingressConflicts = func() string {
	rules := orEmptyList("r.spec", "rules")
	paths := orEmptyList(rules+"[i].?http.orValue({})", "paths")
	host := rules + "[i].host"
	path := paths + "[j].?path.orValue('/')"
	claimants := celrule.OnCluster(otherRoutes) + ".filter(o, o.kind == 'Ingress' && !" + sameResource + " && " + orEmptyList("o.spec", "rules") +
		".exists(or, or.?host.orValue('') == " + host + " && " + orEmptyList("or.?http.orValue({})", "paths") +
		".exists(op, op.?path.orValue('/') == " + path + "))).map(o, " + celrule.NamespaceOf("o") + " + '/' + o.metadata.name)"
	// Each path's claimants are found once, then named.
	xHost := orEmptyList("r.spec", "rules") + "[x.i].host"
	xPath := orEmptyList(orEmptyList("r.spec", "rules")+"[x.i].?http.orValue({})", "paths") + "[x.j].?path.orValue('/')"
	return "lists.range(size(" + rules + ")).filter(i, " + rules + "[i].?host.orValue('') != '').map(i, " +
		"lists.range(size(" + paths + ")).map(j, {'i': i, 'j': j, 'by': " + claimants + "})).flatten()" +
		".filter(x, size(x.by) > 0).map(x, " +
		celrule.Failure("'spec.rules.' + string(x.i) + '.http.paths.' + string(x.j) + '.path'", celrule.Some(xPath),
			"'host ' + "+xHost+" + ' path ' + "+xPath+" + ' is also claimed by Ingress ' + x.by[0]") + ")"
}()

// A Traefik route's match is a rule such as Host(`shop.example.com`) && PathPrefix(`/api`). The
// conflict check compares the rules made only of Host, Path and PathPrefix terms ANDed together,
// each with one or more arguments in backticks or quotes; a rule with any other matcher, such as
// Header or HostRegexp, or with || or !, can split the same host and path between routes, and is
// not compared. v is a name for the comprehension variables, unique within an expression.

// traefikTerms are the ANDed terms of the match rule m, trimmed.
func traefikTerms(m, v string) string {
	return "(" + m + ".split('&&').map(" + v + ", " + v + ".trim()))"
}

// traefikSimple is whether the match rule m is made only of Host, Path and PathPrefix terms.
func traefikSimple(m, v string) string {
	return "(!" + m + ".contains('||') && !" + m + ".contains('!') && " + traefikTerms(m, v) + ".all(" + v +
		", " + v + ".startsWith('Host(') || " + v + ".startsWith('Path(') || " + v + ".startsWith('PathPrefix(')))"
}

// traefikArgs are the arguments of the terms of m starting with matcher, without their quotes,
// each prefixed with prefix.
func traefikArgs(m, v, matcher, prefix string) string {
	open := strconv.Itoa(len(matcher) + 1)
	return traefikTerms(m, v) + ".filter(" + v + ", " + v + ".startsWith('" + matcher + "(')).map(" + v + ", " +
		v + ".substring(" + open + ", size(" + v + ") - 1).split(',').map(" + v + "a, " + v + "a.trim()).map(" + v + "a, '" +
		prefix + "' + " + v + "a.substring(1, size(" + v + "a) - 1))).flatten()"
}

// traefikHosts are the hosts the match rule m names.
func traefikHosts(m, v string) string { return traefikArgs(m, v, "Host", "") }

// traefikPaths are the paths the match rule m names, E: for an exact Path and P: for a
// PathPrefix; a rule naming neither matches every path, as PathPrefix(`/`) does.
func traefikPaths(m, v string) string {
	paths := traefikArgs(m, v, "Path", "E:") + " + " + traefikArgs(m, v+"p", "PathPrefix", "P:")
	return "(size(" + paths + ") == 0 ? ['P:/'] : " + paths + ")"
}

// traefikConflict is whether the match rules m1 and m2 match a host and path in common.
func traefikConflict(m1, m2 string) string {
	return "(" + traefikSimple(m1, "t1") + " && " + traefikSimple(m2, "t2") + " && size(" + traefikHosts(m1, "h1") + ") > 0 && " +
		"sets.intersects(" + traefikHosts(m1, "h1") + ", " + traefikHosts(m2, "h2") + ") && " +
		"sets.intersects(" + traefikPaths(m1, "q1") + ", " + traefikPaths(m2, "q2") + "))"
}

// traefikConflicts fails each route of an IngressRoute whose rule matches a host and path that a
// route of another IngressRoute on the cluster also matches, on an entry point they share. A
// router's rule applies across namespaces, and an IngressRoute naming no entry points is on
// every one.
var traefikConflicts = func() string {
	routes := orEmptyList("r.spec", "routes")
	match := routes + "[i].?match.orValue('')"
	entryPoints := func(x string) string { return orEmptyList(x+".spec", "entryPoints") }
	shareEntryPoint := "(size(" + entryPoints("r") + ") == 0 || size(" + entryPoints("o") + ") == 0 || sets.intersects(" +
		entryPoints("r") + ", " + entryPoints("o") + "))"
	claimants := celrule.OnCluster(otherRoutes) + ".filter(o, o.kind == 'IngressRoute' && !" + sameResource + " && " + shareEntryPoint +
		" && " + orEmptyList("o.spec", "routes") + ".exists(or, " + traefikConflict(match, "or.?match.orValue('')") + "))" +
		".map(o, " + celrule.NamespaceOf("o") + " + '/' + o.metadata.name)"
	// Each route's claimants are found once, then named.
	return "lists.range(size(" + routes + ")).map(i, {'i': i, 'by': " + claimants + "}).filter(x, size(x.by) > 0).map(x, " +
		celrule.Failure("'spec.routes.' + string(x.i) + '.match'", celrule.Some(routes+"[x.i].?match.orValue('')"),
			"'route ' + string(x.i) + ' matches a host and path that IngressRoute ' + x.by[0] + ' matches too'") +
		")"
}()

// celUniqueIngressHost fails a route whose host and path another route of its kind on the cluster
// claims too, so which gets the traffic is up to the controller. A Unit with no Target is on no
// known cluster, so it passes.
var celUniqueIngressHost = celrule.When(celrule.OnACluster,
	"(r.kind == 'Ingress' ? "+ingressConflicts+" : "+traefikConflicts+")")

var uniqueIngressHost = guardrails.Check{Control: "CH-0607", Name: "unique-ingress-host", Rule: "unique-ingress-host",
	DisplayName: "Routes claim their hosts and paths alone",
	Description: "Warns on an Ingress path whose host and path another Ingress on its cluster claims too, and on a Traefik IngressRoute route whose rule matches a host and path a route of another IngressRoute matches, on an entry point they share, so which gets the traffic is up to the controller. An Ingress rule naming no host is not compared, nor is a Traefik rule with matchers other than Host, Path and PathPrefix, or with || or !, which can split the traffic between routes. Not checked for a Unit with no Target. Fix: give one of them another host or path.",
	Engine:      guardrails.EngineCEL, Priority: guardrails.PriorityHigh, ResourceTypes: concat(ingressTypes, traefikRouteTypes), Failures: celUniqueIngressHost,
	OtherData: []guardrails.OtherData{otherRoutes}, Corresponds: []string{"GK:uniqueingresshost", "KY:unique-ingress-paths"}}

// traefikMiddlewareTypes are the types of Traefik's Middlewares, which an IngressRoute's routes
// name to change requests, as a redirectScheme one redirects them to HTTPS.
var traefikMiddlewareTypes = []string{"traefik.io/v1alpha1/Middleware", "traefik.containo.us/v1alpha1/Middleware"}

// otherIngressRoutes and otherMiddlewares are the Traefik IngressRoutes and Middlewares on a
// route's cluster, which traefik-https-redirect reads: the redirect of a host is usually an
// IngressRoute of its own, beside a Middleware shared by every host.
var (
	otherIngressRoutes = guardrails.OtherData{Key: "ingressroutes", ResourceTypes: traefikRouteTypes}
	otherMiddlewares   = guardrails.OtherData{Key: "middlewares", ResourceTypes: traefikMiddlewareTypes}
)

// traefikRuleHosts are the hosts that the Host matchers of the Traefik rule m name, without
// their quotes, however the rule combines them: Host(`a.example.com`), or in Traefik v2
// Host(`a.example.com`, `b.example.com`). HostRegexp is not a Host matcher. The rule is split
// on Host( rather than matched with a regular expression, which vet-cel offers only on a
// Kubernetes toolchain. v is a name for the comprehension variables, unique within an expression.
func traefikRuleHosts(m, v string) string {
	parts, a := v+"p", v+"a"
	return "([" + m + ".split('Host(')].map(" + parts + ", " + parts + ".slice(1, size(" + parts + ")))[0]" +
		".map(" + v + ", " + v + ".split(')')[0].split(',')" +
		".map(" + a + ", " + a + ".trim()).filter(" + a + ", size(" + a + ") > 2).map(" + a + ", " + a + ".substring(1, size(" + a + ") - 1))).flatten())"
}

const traefikHTTPSRedirectCheck = "traefik-https-redirect"

// traefikHTTPSRedirects fails each route of an IngressRoute on the HTTPS entry point that names
// a host no IngressRoute on the HTTP entry point redirects to HTTPS: one with a route naming the
// host and using a Middleware whose redirectScheme is https. An IngressRoute naming no entry
// points is on every one, so it can redirect, and is not itself checked.
var traefikHTTPSRedirects = func() string {
	https, http := param(traefikHTTPSRedirectCheck, "https-entry-point"), param(traefikHTTPSRedirectCheck, "http-entry-point")
	entryPoints := func(x string) string { return orEmptyList(x+".spec", "entryPoints") }
	routes := orEmptyList("r.spec", "routes")
	middlewareNamespace := "(mw.?namespace.orValue('') != '' ? mw.namespace : " + celrule.NamespaceOf("o") + ")"
	redirectsHTTPS := celrule.OnCluster(otherMiddlewares) + ".exists(m, m.metadata.name == mw.name && " +
		celrule.NamespaceOf("m") + " == " + middlewareNamespace + " && m.?spec.?redirectScheme.?scheme.orValue('') == 'https')"
	redirects := celrule.OnCluster(otherIngressRoutes) + ".exists(o, (size(" + entryPoints("o") + ") == 0 || " + http + " in " + entryPoints("o") + ") && " +
		orEmptyList("o.spec", "routes") + ".exists(or, " + traefikRuleHosts("or.?match.orValue('')", "ho") + ".exists(h, h == host) && " +
		orEmptyList("or", "middlewares") + ".exists(mw, " + redirectsHTTPS + ")))"
	// Each route's unredirected hosts are found once, then named.
	return "(" + https + " in " + entryPoints("r") + " ? lists.range(size(" + routes + ")).map(i, {'i': i, 'missing': " +
		traefikRuleHosts(routes+"[i].?match.orValue('')", "hr") + ".filter(host, !" + redirects + ")})" +
		".filter(x, size(x.missing) > 0).map(x, " +
		celrule.Failure("'spec.routes.' + string(x.i) + '.match'", celrule.Some(routes+"[x.i].?match.orValue('')"),
			"'route ' + string(x.i) + ' serves ' + x.missing.join(', ') + ' on the ' + "+https+" + ' entry point, and no IngressRoute on the ' + "+http+
				" + ' entry point redirects ' + (size(x.missing) == 1 ? 'it' : 'them') + ' to HTTPS with a redirectScheme Middleware'") +
		") : [])"
}()

var traefikHTTPSRedirect = guardrails.Check{Control: "CH-0611", Name: traefikHTTPSRedirectCheck, Rule: traefikHTTPSRedirectCheck,
	DisplayName: "Traefik HTTPS routes redirect HTTP",
	Description: "Warns on a route of a Traefik IngressRoute on the HTTPS entry point naming a host that no IngressRoute on the HTTP entry point redirects to HTTPS, with a route naming the host and a Middleware whose redirectScheme is https, so a client asking for http:// gets no answer or an unencrypted one. Hosts are read from Host matchers, not HostRegexp. Optional: for a cluster whose Traefik redirects with an IngressRoute per host; one redirecting every request on the HTTP entry point, in Traefik's static configuration, needs none. Not checked for a Unit with no Target. Fix: add an IngressRoute on the HTTP entry point for the host, using a redirectScheme Middleware.",
	Engine:      guardrails.EngineCEL, Priority: guardrails.PriorityMedium, ResourceTypes: traefikRouteTypes, Optional: true,
	Failures:  celrule.When(celrule.OnACluster, traefikHTTPSRedirects),
	OtherData: []guardrails.OtherData{otherIngressRoutes, otherMiddlewares},
	Params: []guardrails.Param{
		{Name: "https-entry-point", Description: "the Traefik entry point serving HTTPS", Default: "websecure"},
		{Name: "http-entry-point", Description: "the Traefik entry point serving HTTP", Default: "web"},
	}}

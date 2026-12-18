// Copyright (C) ConfigHub, Inc.
// SPDX-License-Identifier: MIT

// Package celruletest evaluates a rule's expression on a resource the way vet-cel
// does, for the packs' tests: vet-cel's own CEL environment and variables on a
// Kubernetes/YAML Unit, with the Kubernetes CEL libraries such as regex(), the
// resource read from YAML as a map, and the result read the way vet-cel reads it.
package celruletest

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/confighub/sdk/function-impl/generic"
	"github.com/confighub/sdk/function-impl/kubernetes"
	"github.com/confighub/sdk/managerkit/guardrails"
	"google.golang.org/protobuf/types/known/structpb"
	"sigs.k8s.io/yaml"
)

// Attribute is one entry of a result's FailedAttributes, with the fields a rule sets.
type Attribute struct {
	ResourceName string
	ResourceType string
	Path         string
	Value        any
	// Checks are the Identifiers of the attribute's Issues: the checks it fails.
	Checks []string
}

// Result is what vet-cel reports for one resource.
type Result struct {
	Passed           bool
	Details          []string
	FailedAttributes []Attribute
}

// Eval evaluates expression on the resource in resourceYAML.
func Eval(t *testing.T, expression, resourceYAML string) Result {
	t.Helper()
	return EvalIn(t, map[string]any{}, expression, resourceYAML)
}

// EvalIn evaluates expression on the resource in resourceYAML with functionContext, the
// FunctionContext as vet-cel sees it: a map of its JSON fields, such as TargetFacts.
func EvalIn(t *testing.T, functionContext map[string]any, expression, resourceYAML string) Result {
	t.Helper()
	return EvalWith(t, functionContext, map[string]any{}, expression, resourceYAML)
}

// EvalWith is EvalIn with params, as vet-cel takes them: each a string, keyed <check>.<name>.
func EvalWith(t *testing.T, functionContext, params map[string]any, expression, resourceYAML string) Result {
	t.Helper()
	return evalOther(t, functionContext, params, nil, nil, expression, resourceYAML)
}

// Other are the resources a check reads besides the one it checks, by OtherData key, each in
// YAML, as a selection would pass them. Each comes from a Unit of the Space OtherSpaceID, other
// than the one checked.
type Other map[string][]string

// OtherSpaceID is the Space of the Units the Other resources come from. A FunctionContext with it
// as SpaceID checks a Unit of the same Space; one with another, or none, a Unit of another.
const OtherSpaceID = "4d6b2a1e-0000-4000-8000-0000000000a1"

// OtherUnitID is the Unit the Other resources come from. A FunctionContext with it as UnitID
// checks that Unit, as when the selection holds the Unit checked.
const OtherUnitID = "4d6b2a1e-0000-4000-8000-0000000000c1"

// evalOther evaluates expression on the resource in resourceYAML with the other resources, in a
// Unit that holds the resources in beside too, as vet-cel passes them all as resources.
func evalOther(t *testing.T, functionContext, params map[string]any, other Other, beside []string, expression, resourceYAML string) Result {
	t.Helper()
	env, err := generic.NewCELEnv(append(append(generic.CELVarOpts(), generic.CELOtherDataVarOpts()...), generic.CELResourcesVarOpts()...),
		kubernetes.K8sCELEnvOpts()...)
	if err != nil {
		t.Fatalf("CEL environment: %v", err)
	}
	ast, issues := env.Compile(expression)
	if issues != nil && issues.Err() != nil {
		t.Fatalf("compile: %v", issues.Err())
	}
	program, err := env.Program(ast)
	if err != nil {
		t.Fatalf("program: %v", err)
	}
	var resource map[string]any
	if err := yaml.Unmarshal([]byte(resourceYAML), &resource); err != nil {
		t.Fatalf("resource: %v", err)
	}
	others, origins := map[string][]any{}, map[string][]any{}
	for key, documents := range other {
		others[key], origins[key] = []any{}, []any{}
		for _, document := range documents {
			var decoded map[string]any
			if err := yaml.Unmarshal([]byte(document), &decoded); err != nil {
				t.Fatalf("other %s: %v", key, err)
			}
			others[key] = append(others[key], decoded)
			origins[key] = append(origins[key], map[string]any{"SpaceID": OtherSpaceID, "UnitID": OtherUnitID})
		}
	}
	activation := generic.CELActivation(resource, params, functionContext)
	activation["other"], activation["otherOrigins"] = others, origins
	resources := []any{resource}
	for _, document := range beside {
		var decoded map[string]any
		if err := yaml.Unmarshal([]byte(document), &decoded); err != nil {
			t.Fatalf("beside: %v", err)
		}
		resources = append(resources, decoded)
	}
	activation["resources"] = resources
	val, _, err := program.Eval(activation)
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	native, err := val.ConvertToNative(reflect.TypeFor[*structpb.Value]())
	if err != nil {
		t.Fatalf("result: %v", err)
	}
	return readResult(t, native.(*structpb.Value).AsInterface())
}

// readResult reads a result as vet-cel does: a bool, or a map of passed, details
// and failed_attributes.
func readResult(t *testing.T, v any) Result {
	t.Helper()
	if b, ok := v.(bool); ok {
		return Result{Passed: b}
	}
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("the expression returned %T, not a bool or a map", v)
	}
	r := Result{Passed: true}
	if passed, ok := m["passed"].(bool); ok {
		r.Passed = passed
	}
	details, _ := m["details"].([]any)
	for _, d := range details {
		r.Details = append(r.Details, fmt.Sprintf("%v", d))
	}
	attributes, _ := m["failed_attributes"].([]any)
	for _, a := range attributes {
		am, ok := a.(map[string]any)
		if !ok {
			t.Fatalf("a failed attribute is %T, not a map", a)
		}
		// vet-cel reads a null as protobuf's NullValue, which it reports as 0.
		if v, present := am["Value"]; present && v == nil {
			t.Errorf("the failed attribute at %v has a null Value; leave a missing value out", am["Path"])
		}
		attribute := Attribute{
			ResourceName: fmt.Sprintf("%v", am["ResourceName"]),
			ResourceType: fmt.Sprintf("%v", am["ResourceType"]),
			Path:         fmt.Sprintf("%v", am["Path"]),
			Value:        am["Value"],
		}
		issues, _ := am["Issues"].([]any)
		for _, issue := range issues {
			if im, ok := issue.(map[string]any); ok {
				attribute.Checks = append(attribute.Checks, fmt.Sprintf("%v", im["Identifier"]))
			}
		}
		r.FailedAttributes = append(r.FailedAttributes, attribute)
	}
	return r
}

// Paths are the paths of a result's failed attributes, in order.
func (r Result) Paths() []string {
	paths := []string{}
	for _, a := range r.FailedAttributes {
		paths = append(paths, a.Path)
	}
	return paths
}

// Expect checks that result failed at exactly paths, with one detail for each,
// and passed when there are none.
func Expect(t *testing.T, result Result, paths ...string) {
	t.Helper()
	if paths == nil {
		paths = []string{}
	}
	if result.Passed != (len(paths) == 0) {
		t.Errorf("passed = %v, want %v", result.Passed, len(paths) == 0)
	}
	if got := result.Paths(); !reflect.DeepEqual(got, paths) {
		t.Errorf("failed paths = %q, want %q", got, paths)
	}
	if len(result.Details) != len(paths) {
		t.Errorf("details = %q, want one for each failed path", result.Details)
	}
}

// ExpectResource checks that every failed attribute of result names the resource.
func ExpectResource(t *testing.T, result Result, name, resourceType string) {
	t.Helper()
	for _, a := range result.FailedAttributes {
		if a.ResourceName != name || a.ResourceType != resourceType {
			t.Errorf("failed attribute names %s %s, want %s %s", a.ResourceType, a.ResourceName, resourceType, name)
		}
	}
}

// EvalCheck evaluates check on the resource in resourceYAML as its rule runs it, and checks
// that each failure names the check.
func EvalCheck(t *testing.T, check guardrails.Check, resourceYAML string) Result {
	t.Helper()
	return EvalCheckIn(t, map[string]any{}, check, resourceYAML)
}

// EvalCheckIn is EvalCheck with functionContext, as EvalIn takes it.
func EvalCheckIn(t *testing.T, functionContext map[string]any, check guardrails.Check, resourceYAML string) Result {
	t.Helper()
	return EvalCheckWith(t, functionContext, nil, check, resourceYAML)
}

// EvalCheckWith is EvalCheckIn with the check's parameters: given, by name, and the defaults of
// the rest, as install writes them.
func EvalCheckWith(t *testing.T, functionContext map[string]any, given map[string]string, check guardrails.Check, resourceYAML string) Result {
	t.Helper()
	return EvalCheckOther(t, functionContext, given, nil, check, resourceYAML)
}

// EvalCheckOther is EvalCheckWith with the other resources the check reads, by its OtherData
// keys. A key the check declares that other leaves out is passed as no resources.
func EvalCheckOther(t *testing.T, functionContext map[string]any, given map[string]string, other Other, check guardrails.Check, resourceYAML string) Result {
	t.Helper()
	return EvalCheckBeside(t, functionContext, given, other, nil, check, resourceYAML)
}

// EvalCheckBeside is EvalCheckOther on a resource whose Unit holds the resources in beside too.
func EvalCheckBeside(t *testing.T, functionContext map[string]any, given map[string]string, other Other, beside []string, check guardrails.Check, resourceYAML string) Result {
	t.Helper()
	for key := range other {
		if !slices.ContainsFunc(check.OtherData, func(data guardrails.OtherData) bool { return data.Key == key }) {
			t.Fatalf("the check %s reads no other data %s", check.Name, key)
		}
	}
	params := map[string]any{}
	for _, p := range check.Params {
		value, ok := given[p.Name]
		if !ok {
			value = p.Default
		}
		params[check.Name+"."+p.Name] = value
	}
	result := evalOther(t, functionContext, params, other, beside, guardrails.CheckExpression([]guardrails.Check{check}), resourceYAML)
	for _, a := range result.FailedAttributes {
		if !reflect.DeepEqual(a.Checks, []string{check.Name}) {
			t.Errorf("the failure at %s names checks %q, want %s", a.Path, a.Checks, check.Name)
		}
	}
	return result
}

// Check is the check of pack named name.
func Check(t *testing.T, pack guardrails.Pack, name string) guardrails.Check {
	t.Helper()
	for _, c := range pack.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("the %s pack has no check %s", pack.Group, name)
	return guardrails.Check{}
}

// unrelated are resources none of the checks is about, with as little in them as
// a resource can have, and their types.
var unrelated = map[string]string{
	"v1/ConfigMap": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n  namespace: shop\n",
	"v1/Secret":    "apiVersion: v1\nkind: Secret\nmetadata:\n  name: token\n  annotations:\n",
}

// UnrelatedResourcesPass checks that the pack's checks are installable, and that each cel check
// of the pack leaves alone a resource it is not about: its rule does not select the resource's
// type, or, for a check of every type, it passes the resource without an error.
func UnrelatedResourcesPass(t *testing.T, pack guardrails.Pack) {
	t.Helper()
	if err := pack.Validate(); err != nil {
		t.Fatalf("the %s pack: %v", pack.Group, err)
	}
	for _, check := range pack.Checks {
		if check.Engine != guardrails.EngineCEL {
			continue
		}
		for resourceType, doc := range unrelated {
			if len(check.ResourceTypes) == 0 {
				Expect(t, EvalCheck(t, check, doc))
			} else if slices.Contains(check.ResourceTypes, resourceType) {
				t.Errorf("check %s selects %s", check.Name, resourceType)
			}
		}
	}
}

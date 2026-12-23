package sourcemappingexecutionengine

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"

	sourcemapping "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/source-mapping"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/strictjson"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/source-mapping-execution-engine/internal/expression"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/source-mapping-execution-engine/internal/pointer"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/source-mapping-execution-engine/internal/profiles"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/source-mapping-execution-engine/internal/selector"
)

// Member names of a transformation program, its forEach object, its rules, and its transformation steps.
const (
	memberSchema         = "$schema"
	memberVersion        = "version"
	memberOnMissing      = "onMissing"
	memberForEach        = "forEach"
	memberRules          = "rules"
	memberTarget         = "target"
	memberValue          = "value"
	memberFrom           = "from"
	memberFromItem       = "fromItem"
	memberCEL            = "cel"
	memberWhen           = "when"
	memberRequired       = "required"
	memberDefault        = "default"
	memberCollect        = "collect"
	memberTransform      = "transform"
	memberTransformChain = "transformChain"
	memberName           = "name"
	memberArgs           = "args"
)

// Values of the program member onMissing.
const (
	onMissingError = "error"
	onMissingSkip  = "skip"
)

// absoluteURIPattern matches the lexical form of an absolute URI that the JSON Schema of the language requires for the
// program member $schema: a scheme, a colon, and only the characters that RFC 3986 allows, with valid percent escapes.
var absoluteURIPattern = regexp.MustCompile(
	`^[A-Za-z][A-Za-z0-9+.-]*:(?:[A-Za-z0-9._~:/?#\[\]@!$&'()*+,;=-]|%[0-9A-Fa-f]{2})*$`)

// CompileTransformation compiles the JSON document of a transformation program for the engine selection e of its
// source mapping descriptor. The program member version MUST equal the selected language version exactly.
//
// The document is decoded once, with the text rules of the language specification and the configured size and
// nesting limits. Noncharacters, numbers of any magnitude, and objects and arrays of any size are accepted, and number
// literals keep their original token. Compilation then validates the members, their types, the modifier combinations,
// the forEach member, the selectors, the targets, and the expressions, and it binds every transformation step against
// the selected execution profile. The returned program keeps no reference to program.
//
// On failure, CompileTransformation returns a nil program and exactly one *[Diagnostic]. Its program location names
// the member that failed as a JSON Pointer, plus the line and column for a failure inside an expression. When the
// program has several violations, the diagnostic is the same on every call: the root members are checked first and
// then the rules in program order, and unknown members are reported in ascending name order.
func (c *Compiler) CompileTransformation(ctx context.Context, e sourcemapping.Engine, program []byte) (
	*TransformationProgram, error,
) {
	// Check the compiler, the context, and the engine selection.
	profile, d := c.beginCompile(ctx, e)
	if d != nil {
		return nil, d
	}

	// Decode the document, and check the context again, because decoding is the first expensive phase.
	document, d := c.decodeProgram(program)
	if d != nil {
		return nil, d
	}
	if d = checkContext(ctx, Location{}); d != nil {
		return nil, d
	}

	// Validate the document and build the compiled program.
	tc := &transformationCompiler{compiler: c, ctx: ctx, profile: profile, engine: e}
	compiled, d := tc.compile(document)
	if d != nil {
		return nil, d
	}
	return compiled, nil
}

// programOptions returns the strictjson options for transformation programs. They keep the text rules of the language
// specification, apply the configured size and depth limits, and relax every other I-JSON restriction. strictjson
// counts the root value as depth 0, while the limits count it as level 1.
func (c *Compiler) programOptions() strictjson.Options {
	options := strictjson.DefaultOptions()
	options.MaxBytes = c.limits.MaxProgramBytes
	options.MaxDepth = c.limits.MaxJSONDepth - 1
	options.MaxObjectMembers = strictjson.NoLimit
	options.MaxArrayEntries = strictjson.NoLimit
	options.MaxStringBytes = strictjson.NoLimit
	options.AllowNoncharacters = true
	options.AllowUnboundedNumbers = true
	return options
}

// decodeProgram decodes the JSON document of a transformation program. It maps a size or depth failure to category
// limit with the name of the limit, and every other decoding failure to category malformed at the document root. The
// messages are engine-authored, so no text of the decoder reaches the diagnostic.
func (c *Compiler) decodeProgram(program []byte) (any, *Diagnostic) {
	// Decode with the program options. The decoder copies every string, so the result shares no memory with program.
	document, err := strictjson.ParseWithOptions(program, c.programOptions())
	if err == nil {
		return document, nil
	}

	// Classify the failure. Only the two configured limits are limit failures.
	switch {
	case errors.Is(err, strictjson.ErrTooLarge):
		return nil, programSizeDiagnostic(c.limits.MaxProgramBytes)
	case errors.Is(err, strictjson.ErrDepth):
		return nil, &Diagnostic{
			Category: CategoryLimit,
			Message: fmt.Sprintf("program JSON nesting exceeds the limit MaxJSONDepth of %d levels",
				c.limits.MaxJSONDepth),
		}
	case len(program) == 0:
		return nil, &Diagnostic{Category: CategoryMalformed, Message: "program is empty"}
	default:
		return nil, &Diagnostic{Category: CategoryMalformed, Message: "program is not a valid JSON document"}
	}
}

// transformationCompiler holds the state of one CompileTransformation call. It belongs to one call, so concurrent
// compilations never share it.
type transformationCompiler struct {
	// compiler provides the limits and the expression environments.
	compiler *Compiler

	// ctx is the context of the call. It is checked before each rule.
	ctx context.Context

	// profile is the selected execution profile that binds the transformation steps.
	profile *profiles.Profile

	// engine is the engine selection of the descriptor.
	engine sourcemapping.Engine

	// ruleEnv compiles the expressions of the rules: the iteration environment for a program with forEach, and the
	// transformation environment otherwise.
	ruleEnv *expression.Environment

	// hasForEach is true when the program has a forEach member, which makes fromItem valid.
	hasForEach bool

	// onMissing is the program-wide action for a selector that selects nothing.
	onMissing missingAction
}

// compile validates the decoded document and returns the compiled program. It checks the root members first and then
// the rules in program order, and it returns the first violation.
func (tc *transformationCompiler) compile(document any) (*TransformationProgram, *Diagnostic) {
	// Require an object with only the members that the language defines.
	root, d := objectAt(document, "", "program")
	if d != nil {
		return nil, d
	}
	if d = unknownMember(root, "", memberSchema, memberVersion, memberOnMissing, memberForEach,
		memberRules); d != nil {
		return nil, d
	}

	// Check the version member against the selection, and the optional root members.
	if d = tc.checkVersion(root); d != nil {
		return nil, d
	}
	if d = checkSchemaURI(root); d != nil {
		return nil, d
	}
	if tc.onMissing, d = onMissingAction(root); d != nil {
		return nil, d
	}

	// Compile forEach before the rules, because it selects the expression scope of the rules.
	program := &TransformationProgram{
		languageVersion:  tc.engine.LanguageVersion,
		executionProfile: tc.engine.ExecutionProfile,
	}
	if raw, found := root[memberForEach]; found {
		tc.hasForEach = true
		if program.forEach, d = tc.compileForEach(raw); d != nil {
			return nil, d
		}
	}
	tc.ruleEnv = tc.compiler.transformationEnv
	if tc.hasForEach {
		tc.ruleEnv = tc.compiler.iterationEnv
	}

	// Compile the rules in program order.
	if program.rules, d = tc.compileRules(root); d != nil {
		return nil, d
	}
	return program, nil
}

// checkVersion requires the member version as a string that equals the selected language version exactly. A missing
// or non-string member fails with category structure, and a different version with category unsupported.
func (tc *transformationCompiler) checkVersion(root map[string]any) *Diagnostic {
	// Require the member and its type.
	raw, found := root[memberVersion]
	if !found {
		return structureDiagnostic("", "program has no member version")
	}
	version, d := stringAt(raw, "/"+memberVersion, "member version")
	if d != nil {
		return d
	}

	// Require the exact selected version, so a program for one patch version is not compiled for another.
	if version != tc.engine.LanguageVersion {
		return &Diagnostic{
			Category: CategoryUnsupported,
			Program:  Location{Pointer: "/" + memberVersion},
			Message:  "program version differs from the selected language version",
		}
	}
	return nil
}

// checkSchemaURI checks the optional member $schema. It must be an absolute URI. It has no effect on evaluation.
func checkSchemaURI(root map[string]any) *Diagnostic {
	// Accept a program without the member.
	raw, found := root[memberSchema]
	if !found {
		return nil
	}

	// Require a string in the lexical form of an absolute URI that also parses as one.
	at := "/" + memberSchema
	text, d := stringAt(raw, at, "member $schema")
	if d != nil {
		return d
	}
	if !absoluteURIPattern.MatchString(text) {
		return structureDiagnostic(at, "member $schema must be an absolute URI")
	}
	if parsed, err := url.Parse(text); err != nil || !parsed.IsAbs() {
		return structureDiagnostic(at, "member $schema must be an absolute URI")
	}
	return nil
}

// onMissingAction returns the program-wide missing value action of the optional member onMissing. The default is
// missingError.
func onMissingAction(root map[string]any) (missingAction, *Diagnostic) {
	// Use the default when the member is absent.
	raw, found := root[memberOnMissing]
	if !found {
		return missingError, nil
	}

	// Accept only the two defined values.
	at := "/" + memberOnMissing
	value, d := stringAt(raw, at, "member onMissing")
	if d != nil {
		return 0, d
	}
	switch value {
	case onMissingError:
		return missingError, nil
	case onMissingSkip:
		return missingSkip, nil
	default:
		return 0, structureDiagnostic(at, "member onMissing must be error or skip")
	}
}

// compileForEach compiles the forEach member: its required selector from and its optional expression when, which sees
// the variables source and item.
func (tc *transformationCompiler) compileForEach(raw any) (*forEachPlan, *Diagnostic) {
	// Require an object with only the members from and when.
	base := "/" + memberForEach
	object, d := objectAt(raw, base, "member forEach")
	if d != nil {
		return nil, d
	}
	if d = unknownMember(object, base, memberFrom, memberWhen); d != nil {
		return nil, d
	}

	// Parse the required selector.
	rawFrom, found := object[memberFrom]
	if !found {
		return nil, structureDiagnostic(base, "member forEach has no member from")
	}
	plan := &forEachPlan{}
	if plan.from, d = parseSelector(rawFrom, base+"/"+memberFrom); d != nil {
		return nil, d
	}

	// Compile the optional condition in the iteration scope.
	if rawWhen, found := object[memberWhen]; found {
		if plan.when, d = tc.compileExpression(tc.compiler.iterationEnv, rawWhen, base+"/"+memberWhen); d != nil {
			return nil, d
		}
	}
	return plan, nil
}

// compileRules compiles the required, non-empty member rules in program order. It checks the context before each
// rule, so a long compilation stops soon after the context ends.
func (tc *transformationCompiler) compileRules(root map[string]any) ([]rulePlan, *Diagnostic) {
	// Require a non-empty array.
	raw, found := root[memberRules]
	if !found {
		return nil, structureDiagnostic("", "program has no member rules")
	}
	base := "/" + memberRules
	array, ok := raw.([]any)
	if !ok {
		return nil, structureDiagnostic(base, "member rules must be an array")
	}
	if len(array) == 0 {
		return nil, structureDiagnostic(base, "member rules must contain at least one rule")
	}

	// Compile each rule, and stop at the first failure.
	rules := make([]rulePlan, 0, len(array))
	for i, rawRule := range array {
		at := base + "/" + strconv.Itoa(i)
		if d := checkContext(tc.ctx, Location{Pointer: at}); d != nil {
			return nil, d
		}
		rule, d := tc.compileRule(rawRule, at)
		if d != nil {
			return nil, d
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

// compileRule compiles the rule at the program location at. It checks, in this order, the members, the target, the
// value source, the member types, the modifier combinations, fromItem without forEach, the selector, the expressions,
// and the transformation steps.
func (tc *transformationCompiler) compileRule(raw any, at string) (rulePlan, *Diagnostic) {
	// Require an object with only the members that a rule defines.
	rule, d := objectAt(raw, at, "rule")
	if d != nil {
		return rulePlan{}, d
	}
	if d = unknownMember(rule, at, memberTarget, memberValue, memberFrom, memberFromItem, memberCEL, memberWhen,
		memberRequired, memberDefault, memberCollect, memberTransform, memberTransformChain); d != nil {
		return rulePlan{}, d
	}
	plan := rulePlan{pointer: at}

	// Parse the required target.
	if plan.target, d = parseTarget(rule, at); d != nil {
		return rulePlan{}, d
	}

	// Determine the single value source, and check the member types and the modifier combinations.
	if plan.source, d = valueSourceOf(rule, at); d != nil {
		return rulePlan{}, d
	}
	if d = checkRuleTypes(rule, at); d != nil {
		return rulePlan{}, d
	}
	if d = checkModifiers(rule, at, plan.source); d != nil {
		return rulePlan{}, d
	}
	if plan.source == sourceFromItem && !tc.hasForEach {
		return rulePlan{}, structureDiagnostic(at+"/"+memberFromItem, "member fromItem requires a program with forEach")
	}

	// Prepare the value source and the modifiers.
	if d = tc.compileValueSource(rule, at, &plan); d != nil {
		return rulePlan{}, d
	}
	if rawWhen, found := rule[memberWhen]; found {
		if plan.when, d = tc.compileExpression(tc.ruleEnv, rawWhen, at+"/"+memberWhen); d != nil {
			return rulePlan{}, d
		}
	}

	// Bind the transformation steps against the selected profile.
	if plan.steps, d = tc.bindSteps(rule, at); d != nil {
		return rulePlan{}, d
	}
	return plan, nil
}

// parseTarget parses the required member target of the rule at the program location at.
func parseTarget(rule map[string]any, at string) (*pointer.Target, *Diagnostic) {
	// Require the member as a string.
	raw, found := rule[memberTarget]
	if !found {
		return nil, structureDiagnostic(at, "rule has no member target")
	}
	targetAt := at + "/" + memberTarget
	text, d := stringAt(raw, targetAt, "member target")
	if d != nil {
		return nil, d
	}

	// Parse the pointer once, so evaluation only walks its tokens.
	target, err := pointer.Parse(text)
	if err != nil {
		return nil, &Diagnostic{Category: CategoryTarget, Program: Location{Pointer: targetAt}, Message: err.Error()}
	}
	return target, nil
}

// valueSourceOf returns the single value source of the rule at the program location at. A rule MUST contain exactly
// one of value, from, fromItem, and cel. The presence of the member decides, so "value": null is a value source.
func valueSourceOf(rule map[string]any, at string) (valueSource, *Diagnostic) {
	// Collect the value sources in a fixed order.
	var sources []valueSource
	for _, candidate := range []struct {
		member string
		source valueSource
	}{
		{memberValue, sourceLiteral},
		{memberFrom, sourceFrom},
		{memberFromItem, sourceFromItem},
		{memberCEL, sourceExpression},
	} {
		if _, found := rule[candidate.member]; found {
			sources = append(sources, candidate.source)
		}
	}

	// Require exactly one.
	if len(sources) != 1 {
		return 0, structureDiagnostic(at, "rule must contain exactly one of value, from, fromItem, and cel")
	}
	return sources[0], nil
}

// checkRuleTypes checks the JSON types of the members of the rule at the program location at. The members value and
// default accept any JSON value, and the transformation steps are checked when they are bound.
func checkRuleTypes(rule map[string]any, at string) *Diagnostic {
	// Check the string members and the boolean members in a fixed order.
	for _, member := range []string{memberFrom, memberFromItem, memberCEL, memberWhen} {
		if raw, found := rule[member]; found {
			if _, d := stringAt(raw, at+"/"+member, "member "+member); d != nil {
				return d
			}
		}
	}
	for _, member := range []string{memberRequired, memberCollect} {
		if raw, found := rule[member]; found {
			if _, ok := raw.(bool); !ok {
				return structureDiagnostic(at+"/"+member, "member "+member+" must be a boolean")
			}
		}
	}
	return nil
}

// checkModifiers checks the modifier combination rules of the language specification for the rule at the program
// location at with the given value source. The diagnostic points to the modifier that violates a rule.
func checkModifiers(rule map[string]any, at string, source valueSource) *Diagnostic {
	// required, default, and collect are modifiers of selector value sources only.
	if source == sourceLiteral || source == sourceExpression {
		for _, member := range []string{memberRequired, memberDefault, memberCollect} {
			if _, found := rule[member]; found {
				return structureDiagnostic(at+"/"+member,
					"member "+member+" is allowed only with the value sources from and fromItem")
			}
		}
	}

	// A rule has at most one of transform and transformChain.
	_, hasTransform := rule[memberTransform]
	_, hasChain := rule[memberTransformChain]
	if hasTransform && hasChain {
		return structureDiagnostic(at+"/"+memberTransformChain,
			"member transformChain is not allowed together with transform")
	}

	// default and collect exclude each other, and "required": true excludes both, because the rule could never fail.
	_, hasDefault := rule[memberDefault]
	_, hasCollect := rule[memberCollect]
	required, _ := rule[memberRequired].(bool)
	switch {
	case hasDefault && hasCollect:
		return structureDiagnostic(at+"/"+memberCollect, "member collect is not allowed together with default")
	case required && hasDefault:
		return structureDiagnostic(at+"/"+memberRequired, "member required must not be true together with default")
	case required && hasCollect:
		return structureDiagnostic(at+"/"+memberRequired, "member required must not be true together with collect")
	}
	return nil
}

// compileValueSource prepares the value source of the rule at the program location at and stores it in plan: the
// literal, the parsed selector with its collect flag and missing value action, or the compiled expression.
func (tc *transformationCompiler) compileValueSource(rule map[string]any, at string, plan *rulePlan) *Diagnostic {
	var d *Diagnostic
	switch plan.source {
	case sourceLiteral:
		// Keep the decoded literal. Evaluation assigns a deep copy of it.
		plan.literal = rule[memberValue]
	case sourceFrom, sourceFromItem:
		// Parse the selector and resolve the handling of a missing value once.
		member := memberFrom
		if plan.source == sourceFromItem {
			member = memberFromItem
		}
		if plan.selector, d = parseSelector(rule[member], at+"/"+member); d != nil {
			return d
		}
		plan.collect, _ = rule[memberCollect].(bool)
		plan.missing, plan.defaultValue = tc.missingOf(rule)
	case sourceExpression:
		// Compile the expression in the scope of the rules.
		plan.expression, d = tc.compileExpression(tc.ruleEnv, rule[memberCEL], at+"/"+memberCEL)
	}
	return d
}

// missingOf resolves the missing value action of a selector rule in the precedence order of the language
// specification: default, then required, then the program member onMissing. It also returns the default value.
func (tc *transformationCompiler) missingOf(rule map[string]any) (missingAction, any) {
	if value, found := rule[memberDefault]; found {
		return missingDefault, value
	}
	if required, found := rule[memberRequired].(bool); found {
		if required {
			return missingError, nil
		}
		return missingSkip, nil
	}
	return tc.onMissing, nil
}

// bindSteps binds the transformation steps of the member transform or transformChain of the rule at the program
// location at. It returns an empty list for a rule without steps.
func (tc *transformationCompiler) bindSteps(rule map[string]any, at string) ([]stepPlan, *Diagnostic) {
	// A single step binds at the member transform.
	if raw, found := rule[memberTransform]; found {
		step, d := tc.bindStep(raw, at+"/"+memberTransform)
		if d != nil {
			return nil, d
		}
		return []stepPlan{step}, nil
	}

	// A chain is a non-empty array of steps that bind in application order.
	raw, found := rule[memberTransformChain]
	if !found {
		return []stepPlan{}, nil
	}
	chainAt := at + "/" + memberTransformChain
	chain, ok := raw.([]any)
	if !ok {
		return nil, structureDiagnostic(chainAt, "member transformChain must be an array")
	}
	if len(chain) == 0 {
		return nil, structureDiagnostic(chainAt, "member transformChain must contain at least one step")
	}
	steps := make([]stepPlan, 0, len(chain))
	for i, rawStep := range chain {
		step, d := tc.bindStep(rawStep, chainAt+"/"+strconv.Itoa(i))
		if d != nil {
			return nil, d
		}
		steps = append(steps, step)
	}
	return steps, nil
}

// bindStep validates the transformation step at the program location at and binds it against the selected profile.
// A function that the profile does not contain fails with category function at the step, and arguments that the
// function rejects fail with category function at the member args.
func (tc *transformationCompiler) bindStep(raw any, at string) (stepPlan, *Diagnostic) {
	// Require an object with a string name and an optional object args.
	step, d := objectAt(raw, at, "transformation step")
	if d != nil {
		return stepPlan{}, d
	}
	if d = unknownMember(step, at, memberName, memberArgs); d != nil {
		return stepPlan{}, d
	}
	rawName, found := step[memberName]
	if !found {
		return stepPlan{}, structureDiagnostic(at, "transformation step has no member name")
	}
	name, d := stringAt(rawName, at+"/"+memberName, "member name")
	if d != nil {
		return stepPlan{}, d
	}
	var args map[string]any
	argsAt := at
	if rawArgs, hasArgs := step[memberArgs]; hasArgs {
		argsAt = at + "/" + memberArgs
		if args, d = objectAt(rawArgs, argsAt, "member args"); d != nil {
			return stepPlan{}, d
		}
	}

	// Look up the function by its exact, case-sensitive name. Names outside the function name grammar never match.
	function, found := tc.profile.Function(name)
	if !found {
		return stepPlan{}, &Diagnostic{
			Category: CategoryFunction,
			Program:  Location{Pointer: at},
			Message:  "function is not defined in the selected execution profile",
		}
	}

	// Bind the arguments once, so evaluation only applies the bound step.
	bound, err := function.Bind(args)
	if err != nil {
		return stepPlan{}, &Diagnostic{Category: CategoryFunction, Program: Location{Pointer: argsAt}, Message: err.Error()}
	}
	return stepPlan{pointer: at, name: name, step: bound}, nil
}

// compileExpression compiles the expression member raw at the program location at in env. A member that is not a
// string fails with category structure, and a failed compilation with category expression or limit.
func (tc *transformationCompiler) compileExpression(env *expression.Environment, raw any, at string) (
	*expression.Program, *Diagnostic,
) {
	// Require a string.
	text, d := stringAt(raw, at, "expression member")
	if d != nil {
		return nil, d
	}

	// Compile, and report the position inside the expression text.
	program, err := env.Compile(text)
	if err != nil {
		return nil, tc.compiler.expressionDiagnostic(err, at)
	}
	return program, nil
}

// parseSelector parses the selector member raw at the program location at. A member that is not a string fails with
// category structure, and selector text outside the accepted subset with category selector.
func parseSelector(raw any, at string) (*selector.Selector, *Diagnostic) {
	// Require a string.
	text, d := stringAt(raw, at, "selector member")
	if d != nil {
		return nil, d
	}

	// Parse once, so evaluation only walks the segments. The parse error text is engine-authored.
	parsed, err := selector.Parse(text)
	if err != nil {
		return nil, &Diagnostic{Category: CategorySelector, Program: Location{Pointer: at}, Message: err.Error()}
	}
	return parsed, nil
}

// objectAt returns raw as a JSON object, or a diagnostic of category structure at the program location at that names
// what must be an object.
func objectAt(raw any, at, what string) (map[string]any, *Diagnostic) {
	object, ok := raw.(map[string]any)
	if !ok {
		return nil, structureDiagnostic(at, what+" must be a JSON object")
	}
	return object, nil
}

// stringAt returns raw as a string, or a diagnostic of category structure at the program location at that names what
// must be a string.
func stringAt(raw any, at, what string) (string, *Diagnostic) {
	text, ok := raw.(string)
	if !ok {
		return "", structureDiagnostic(at, what+" must be a string")
	}
	return text, nil
}

// unknownMember returns a diagnostic of category structure for the first member of object, in ascending name order,
// that is not in allowed. The diagnostic points to the unknown member below the program location at. It returns nil
// when every member is allowed.
func unknownMember(object map[string]any, at string, allowed ...string) *Diagnostic {
	// Collect the unknown names and sort them, so the result does not depend on map iteration order.
	var unknown []string
	for name := range object {
		if !slices.Contains(allowed, name) {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	slices.Sort(unknown)

	// Point to the member, and keep its name out of the message, because the pointer already names it.
	return structureDiagnostic(pointer.AppendToken(at, unknown[0]), "member is not defined at this location")
}

// structureDiagnostic returns a diagnostic of category structure at the program location at.
func structureDiagnostic(at, message string) *Diagnostic {
	return &Diagnostic{Category: CategoryStructure, Program: Location{Pointer: at}, Message: message}
}

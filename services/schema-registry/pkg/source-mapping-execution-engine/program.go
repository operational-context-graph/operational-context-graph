package sourcemappingexecutionengine

import (
	sourcemapping "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/source-mapping"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/source-mapping-execution-engine/internal/expression"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/source-mapping-execution-engine/internal/pointer"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/source-mapping-execution-engine/internal/profiles"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/source-mapping-execution-engine/internal/selector"
)

// ConditionProgram is a compiled condition program. It is immutable and safe for concurrent use by multiple
// goroutines. It holds no reference to the program bytes that it was compiled from.
type ConditionProgram struct {
	// expression is the compiled, validated CEL expression of the program.
	expression *expression.Program

	// languageVersion is the language version that the descriptor selected.
	languageVersion string

	// executionProfile is the identifier of the execution profile that the descriptor selected.
	executionProfile string
}

// LanguageVersion returns the language version that the program was compiled for.
func (p *ConditionProgram) LanguageVersion() string {
	return p.languageVersion
}

// ExecutionProfile returns the identifier of the execution profile that the program was compiled for.
func (p *ConditionProgram) ExecutionProfile() string {
	return p.executionProfile
}

// TransformationProgram is a compiled transformation program. It is immutable and safe for concurrent use by multiple
// goroutines. Every step that does not depend on a source record is done: the document is decoded and validated, the
// selectors and targets are parsed, the expressions are compiled, and the transformation steps are bound. It holds no
// reference to the program bytes that it was compiled from.
type TransformationProgram struct {
	// forEach is the iteration plan of a program with forEach, and nil for a program without it.
	forEach *forEachPlan

	// rules are the rule plans in program order. A compiled program has at least one rule.
	rules []rulePlan

	// languageVersion is the language version that the descriptor selected and the program declared.
	languageVersion string

	// executionProfile is the identifier of the execution profile that the descriptor selected.
	executionProfile string
}

// Cardinality returns [sourcemapping.CardinalityMany] for a program with forEach and [sourcemapping.CardinalityOne]
// for a program without it. Callers compare it with the cardinality that the descriptor declares for the program.
func (p *TransformationProgram) Cardinality() sourcemapping.Cardinality {
	if p.forEach != nil {
		return sourcemapping.CardinalityMany
	}
	return sourcemapping.CardinalityOne
}

// LanguageVersion returns the language version that the program was compiled for.
func (p *TransformationProgram) LanguageVersion() string {
	return p.languageVersion
}

// ExecutionProfile returns the identifier of the execution profile that the program was compiled for.
func (p *TransformationProgram) ExecutionProfile() string {
	return p.executionProfile
}

// forEachPlan is the compiled forEach member of a transformation program.
type forEachPlan struct {
	// from selects the items from the source record.
	from *selector.Selector

	// when decides whether an item produces a record. It is nil when forEach has no when member.
	when *expression.Program
}

// valueSource identifies the member that supplies the value of a rule.
type valueSource int

// Value sources of a rule. Exactly one of them is present in every rule.
const (
	// sourceLiteral is the member value, a JSON literal.
	sourceLiteral valueSource = iota + 1

	// sourceFrom is the member from, a selector that reads from the source record.
	sourceFrom

	// sourceFromItem is the member fromItem, a selector that reads from the current item.
	sourceFromItem

	// sourceExpression is the member cel, a CEL expression.
	sourceExpression
)

// missingAction is what a rule does when its selector selects nothing. The compiler resolves it from default,
// required, and onMissing, so evaluation needs no further lookup.
type missingAction int

// Missing value actions, in the precedence order of the language specification.
const (
	// missingDefault uses the default value of the rule.
	missingDefault missingAction = iota + 1

	// missingError fails the evaluation with category missing.
	missingError

	// missingSkip skips the rule.
	missingSkip
)

// rulePlan is one compiled rule of a transformation program.
type rulePlan struct {
	// pointer is the JSON Pointer of the rule in the program, such as "/rules/2". Runtime diagnostics use it.
	pointer string

	// target is the parsed target pointer.
	target *pointer.Target

	// source is the value source of the rule.
	source valueSource

	// literal is the decoded value of the member value. It is meaningful for sourceLiteral only, and evaluation
	// assigns a deep copy of it.
	literal any

	// selector is the parsed selector of from or fromItem. It is nil for the other value sources.
	selector *selector.Selector

	// expression is the compiled expression of cel. It is nil for the other value sources.
	expression *expression.Program

	// when decides whether the rule applies. It is nil when the rule has no when member.
	when *expression.Program

	// collect is true when the rule collects all selected values into an array.
	collect bool

	// missing is the action for a selector that selects nothing. It is meaningful for selector value sources only.
	missing missingAction

	// defaultValue is the decoded value of the member default. It is meaningful when missing is missingDefault, and
	// evaluation uses a deep copy of it.
	defaultValue any

	// steps are the bound transformation steps in application order. It is empty when the rule has no step.
	steps []stepPlan
}

// stepPlan is one bound transformation step of a rule.
type stepPlan struct {
	// pointer is the JSON Pointer of the step in the program, such as "/rules/0/transform". Runtime diagnostics use it.
	pointer string

	// name is the function name that lineage reports.
	name string

	// step is the bound step of the function. Evaluation calls it without a lookup by name.
	step profiles.Step
}

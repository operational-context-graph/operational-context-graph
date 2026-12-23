package sourcemappingexecutionengine

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	sourcemapping "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/source-mapping"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/source-mapping-execution-engine/internal/expression"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/source-mapping-execution-engine/internal/profiles"
)

// Static limits of the source mapping language specification. They are the defaults of [Limits] and the smallest
// values that a compiler accepts.
const (
	// staticMaxProgramBytes is the size limit of a program file in bytes.
	staticMaxProgramBytes = 262144

	// staticMaxJSONDepth is the nesting limit of the JSON values of a transformation program. The root value is
	// level 1.
	staticMaxJSONDepth = 64

	// staticMaxExpressionDepth is the nesting limit of the syntax tree of one expression. The root node is level 1.
	staticMaxExpressionDepth = 64
)

// languageID is the only language that the compiler accepts in [sourcemapping.Engine.Language].
const languageID = "ocg-sml"

// languageVersionPattern matches the supported language versions 0.1.x. Every part is a decimal integer without a
// leading zero, as semantic versioning defines, and pre-release and build suffixes do not match.
var languageVersionPattern = regexp.MustCompile(`^0\.1\.(0|[1-9][0-9]*)$`)

// Largest values that a compiler accepts for the depth fields of [Limits]. [NewCompiler] rejects a larger value with a
// diagnostic of category invalid-argument.
const (
	// MaxJSONDepthCeiling is the largest accepted value of [Limits.MaxJSONDepth]. The JSON decoder of the Go standard
	// library rejects documents with more nesting levels on its own. A larger limit would therefore report such
	// programs as malformed instead of reporting the exceeded limit.
	MaxJSONDepthCeiling = 10000

	// MaxExpressionDepthCeiling is the largest accepted value of [Limits.MaxExpressionDepth]. It bounds the time of
	// one expression compilation, which the context cannot interrupt. The cel-go type checker needs time that grows
	// with the cube of the depth for nested list and map literals. At this depth, the slowest such expression compiles
	// in about a tenth of a second, while at twice this depth it needs about one second.
	MaxExpressionDepthCeiling = 128
)

// Limits configures the compile limits of a [Compiler]. Every field MUST be at least its value in [DefaultLimits],
// which equals the static limit of the language specification. MaxJSONDepth MUST be at most [MaxJSONDepthCeiling],
// and MaxExpressionDepth MUST be at most [MaxExpressionDepthCeiling]. The zero value is therefore invalid and never
// means "use the default".
type Limits struct {
	// MaxProgramBytes is the largest accepted size of a program in bytes. The default and minimum is 262144.
	MaxProgramBytes int

	// MaxJSONDepth is the largest accepted nesting depth of the JSON values of a transformation program. The root value
	// is level 1. The default and minimum is 64, and the maximum is [MaxJSONDepthCeiling].
	MaxJSONDepth int

	// MaxExpressionDepth is the largest accepted depth of the syntax tree of one expression. The root node is level 1.
	// The default and minimum is 64, and the maximum is [MaxExpressionDepthCeiling].
	MaxExpressionDepth int
}

// DefaultLimits returns the static limits of the language specification: 262144 program bytes, 64 levels of JSON
// nesting, and 64 levels of expression syntax tree nesting. A [Compiler] built without [WithLimits] uses them.
func DefaultLimits() Limits {
	return Limits{
		MaxProgramBytes:    staticMaxProgramBytes,
		MaxJSONDepth:       staticMaxJSONDepth,
		MaxExpressionDepth: staticMaxExpressionDepth,
	}
}

// validate returns a diagnostic of category invalid-argument that names the first field outside its accepted range.
// Every field must be at least its static limit, and a depth field must be at most its ceiling. It returns nil when
// every field is in range.
func (l Limits) validate() *Diagnostic {
	// Check the fields in declaration order, so the reported field does not depend on map or field iteration. A most
	// value of 0 means that the field has no ceiling.
	minimum := DefaultLimits()
	for _, field := range []struct {
		name               string
		value, least, most int
	}{
		{"MaxProgramBytes", l.MaxProgramBytes, minimum.MaxProgramBytes, 0},
		{"MaxJSONDepth", l.MaxJSONDepth, minimum.MaxJSONDepth, MaxJSONDepthCeiling},
		{"MaxExpressionDepth", l.MaxExpressionDepth, minimum.MaxExpressionDepth, MaxExpressionDepthCeiling},
	} {
		// Reject values below the static limit of the language specification.
		if field.value < field.least {
			return &Diagnostic{
				Category: CategoryInvalidArgument,
				Message:  fmt.Sprintf("limit %s must be at least %d", field.name, field.least),
			}
		}

		// Reject values above the ceiling of a depth field.
		if field.most > 0 && field.value > field.most {
			return &Diagnostic{
				Category: CategoryInvalidArgument,
				Message:  fmt.Sprintf("limit %s must be at most %d", field.name, field.most),
			}
		}
	}
	return nil
}

// compilerConfig collects the settings that [Option] values apply before [NewCompiler] validates them.
type compilerConfig struct {
	// limits are the compile limits of the compiler.
	limits Limits
}

// Option configures a [Compiler] at construction. Options are applied in order, so a later option overrides an
// earlier option of the same kind. [NewCompiler] ignores a nil Option.
type Option func(*compilerConfig)

// WithLimits returns an [Option] that sets the compile limits of a [Compiler]. [NewCompiler] fails with a diagnostic of
// category invalid-argument when a field of l is below its value in [DefaultLimits], or when a depth field is above
// its ceiling.
func WithLimits(l Limits) Option {
	return func(c *compilerConfig) {
		c.limits = l
	}
}

// Compiler turns condition and transformation program bytes into immutable compiled programs. A Compiler is immutable
// after construction and safe for concurrent use by multiple goroutines. Compiled programs share no mutable state with
// each other or with the compiler.
//
// A Compiler MUST be created with [NewCompiler]. Compile calls on a nil or zero Compiler fail with a diagnostic of
// category invalid-argument.
type Compiler struct {
	// limits are the validated compile limits.
	limits Limits

	// registry holds the execution profiles that programs can select. It is immutable.
	registry *profiles.Registry

	// conditionEnv compiles condition programs, which see the variable source.
	conditionEnv *expression.Environment

	// transformationEnv compiles the expressions of transformation programs without forEach.
	transformationEnv *expression.Environment

	// iterationEnv compiles the expressions of transformation programs with forEach, which also see the variable item.
	iterationEnv *expression.Environment
}

// NewCompiler returns a compiler configured by opts. Without options, the compiler uses [DefaultLimits]. Nil options
// are ignored.
//
// NewCompiler returns no compiler and a *[Diagnostic] of category invalid-argument when a configured limit is below
// its static limit, including zero and negative values, or when a depth limit is above its ceiling.
func NewCompiler(opts ...Option) (*Compiler, error) {
	// Apply the options to the defaults, and reject limits outside their accepted ranges.
	config := compilerConfig{limits: DefaultLimits()}
	for _, opt := range opts {
		if opt != nil {
			opt(&config)
		}
	}
	if d := config.limits.validate(); d != nil {
		return nil, d
	}

	// Build one immutable CEL environment per expression scope. They hold the expression depth limit.
	c := &Compiler{limits: config.limits, registry: profiles.Builtin()}
	envs := []struct {
		target **expression.Environment
		scope  expression.Scope
	}{
		{&c.conditionEnv, expression.ScopeCondition},
		{&c.transformationEnv, expression.ScopeTransformation},
		{&c.iterationEnv, expression.ScopeIteration},
	}
	for _, e := range envs {
		env, err := expression.NewEnvironment(e.scope, config.limits.MaxExpressionDepth)
		if err != nil {
			return nil, &Diagnostic{
				Category: CategoryInvalidArgument,
				Message:  "compiler cannot build the expression environments for the configured limits",
			}
		}
		*e.target = env
	}
	return c, nil
}

// Limits returns the compile limits of the compiler. It returns the zero value for a nil compiler.
func (c *Compiler) Limits() Limits {
	if c == nil {
		return Limits{}
	}
	return c.limits
}

// usable reports whether c was built by [NewCompiler], so compile calls can rely on its environments and registry.
func (c *Compiler) usable() bool {
	return c != nil && c.registry != nil && c.conditionEnv != nil && c.transformationEnv != nil &&
		c.iterationEnv != nil
}

// checkContext returns a diagnostic of category invalid-argument for a nil context, and a diagnostic of category
// canceled with the program location at when the context has ended. It returns nil when the call can continue.
func checkContext(ctx context.Context, at Location) *Diagnostic {
	// A nil context is a caller error, and calling its methods would panic.
	if ctx == nil {
		return &Diagnostic{Category: CategoryInvalidArgument, Message: "context must not be nil"}
	}

	// An ended context stops the call. The diagnostic wraps the context error for errors.Is.
	if err := ctx.Err(); err != nil {
		return newCanceledDiagnostic(err, at, "")
	}
	return nil
}

// beginCompile runs the checks that every compile call starts with: the compiler, the context, and the engine
// selection. It returns the selected profile, or a diagnostic when compilation cannot start.
func (c *Compiler) beginCompile(ctx context.Context, e sourcemapping.Engine) (*profiles.Profile, *Diagnostic) {
	// Check the receiver and the context before reading the selection.
	if !c.usable() {
		return nil, &Diagnostic{Category: CategoryInvalidArgument, Message: "compiler must be created with NewCompiler"}
	}
	if d := checkContext(ctx, Location{}); d != nil {
		return nil, d
	}

	// Check the engine selection of the descriptor.
	return c.selectEngine(e)
}

// selectEngine checks the language, the language version, and the execution profile of the descriptor selection e,
// in this order, and returns the selected profile. It returns a diagnostic of category unsupported for an empty or
// unknown language, a language version other than 0.1.x, and an empty or unknown profile identifier. Profile
// identifiers are compared as exact, case-sensitive strings, and the compiler never falls back to another profile.
func (c *Compiler) selectEngine(e sourcemapping.Engine) (*profiles.Profile, *Diagnostic) {
	// Accept only the source mapping language of this engine.
	if e.Language != languageID {
		return nil, &Diagnostic{Category: CategoryUnsupported, Message: "language is not supported, want ocg-sml"}
	}

	// Accept only the language versions 0.1.x. The versions 0.0.x were never published, so they are rejected.
	if !languageVersionPattern.MatchString(e.LanguageVersion) {
		return nil, &Diagnostic{
			Category: CategoryUnsupported,
			Message:  "language version is not supported, want 0.1.x",
		}
	}

	// Look up the profile by its exact identifier.
	profile, found := c.registry.Profile(e.ExecutionProfile)
	if !found {
		return nil, &Diagnostic{Category: CategoryUnsupported, Message: "execution profile is not supported"}
	}
	return profile, nil
}

// expressionDiagnostic converts a compile failure of the expression at pointer to a diagnostic. The expression error
// kind limit becomes category limit with a message that names the limit, and every other kind becomes category
// expression. The line and column point into the expression text.
func (c *Compiler) expressionDiagnostic(err error, pointer string) *Diagnostic {
	// Keep the position of the first problem inside the expression.
	d := &Diagnostic{Category: CategoryExpression, Program: Location{Pointer: pointer}, Message: "expression is invalid"}
	exprErr, ok := errors.AsType[*expression.Error](err)
	if !ok {
		return d
	}
	d.Program.Line, d.Program.Column = exprErr.Line, exprErr.Column

	// Name the limit for a too deep expression, and keep the cel-go compile message, which describes program text.
	if exprErr.Kind == expression.KindLimit {
		d.Category = CategoryLimit
		d.Message = fmt.Sprintf("expression syntax tree exceeds the limit MaxExpressionDepth of %d levels",
			c.limits.MaxExpressionDepth)
		return d
	}
	if exprErr.Message != "" {
		d.Message = exprErr.Message
	}
	return d
}

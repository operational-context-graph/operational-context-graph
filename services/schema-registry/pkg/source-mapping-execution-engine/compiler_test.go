package sourcemappingexecutionengine

import (
	"fmt"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sourcemapping "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/source-mapping"
)

// TestDefaultLimits verifies the scenario "Default limits": the defaults equal the static limits of the language
// specification, 256 KiB of program text and 64 levels of JSON and expression nesting, and a compiler built without
// options reports them.
func TestDefaultLimits(t *testing.T) {
	// The defaults are the static limits of the language specification.
	want := Limits{MaxProgramBytes: 262144, MaxJSONDepth: 64, MaxExpressionDepth: 64}
	assert.Equal(t, want, DefaultLimits())

	// A compiler without options and a compiler with the explicit defaults report the same limits.
	assert.Equal(t, want, newTestCompiler(t).Limits())
	assert.Equal(t, want, newTestCompiler(t, WithLimits(DefaultLimits())).Limits())
}

// TestWithLimitsRaisesLimits verifies that a compiler accepts limits above the static limits and reports exactly the
// configured values. Options apply in order, so the last WithLimits wins, and a nil option is ignored.
func TestWithLimitsRaisesLimits(t *testing.T) {
	// Configure every limit above its static limit.
	raised := Limits{MaxProgramBytes: 2 * 262144, MaxJSONDepth: 128, MaxExpressionDepth: 100}
	assert.Equal(t, raised, newTestCompiler(t, WithLimits(raised)).Limits())

	// The last option wins, and a nil option changes nothing.
	assert.Equal(t, raised, newTestCompiler(t, WithLimits(DefaultLimits()), nil, WithLimits(raised)).Limits())

	// The largest values are valid: the program size has no ceiling, and each depth field accepts its ceiling.
	largest := Limits{
		MaxProgramBytes:    math.MaxInt,
		MaxJSONDepth:       MaxJSONDepthCeiling,
		MaxExpressionDepth: MaxExpressionDepthCeiling,
	}
	assert.Equal(t, largest, newTestCompiler(t, WithLimits(largest)).Limits())
	assert.Equal(t, 10000, MaxJSONDepthCeiling)
	assert.Equal(t, 128, MaxExpressionDepthCeiling)
}

// TestLimitsAboveCeiling verifies the ceilings of the depth fields: a value one above the ceiling and the largest int
// fail compiler construction with category invalid-argument, and the diagnostic names the field and its ceiling. The
// ceilings keep one compilation bounded in time and keep the JSON depth below the limit of the Go JSON decoder.
func TestLimitsAboveCeiling(t *testing.T) {
	cases := []struct {
		field   string
		ceiling int
		set     func(*Limits, int)
	}{
		{"MaxJSONDepth", MaxJSONDepthCeiling, func(l *Limits, v int) { l.MaxJSONDepth = v }},
		{"MaxExpressionDepth", MaxExpressionDepthCeiling, func(l *Limits, v int) { l.MaxExpressionDepth = v }},
	}
	for _, tc := range cases {
		for _, value := range []int{tc.ceiling + 1, math.MaxInt} {
			t.Run(fmt.Sprintf("%s=%d", tc.field, value), func(t *testing.T) {
				// Raise one field above its ceiling and keep the others at their defaults.
				limits := DefaultLimits()
				tc.set(&limits, value)
				c, err := NewCompiler(WithLimits(limits))
				assert.Nil(t, c)
				d := requireDiagnostic(t, err, CategoryInvalidArgument)
				assert.Contains(t, d.Message, tc.field)
				assert.Contains(t, d.Message, fmt.Sprintf("at most %d", tc.ceiling))
			})
		}
	}
}

// TestLimitsBelowMinimum verifies the scenario "Configured value below the minimum": the zero Limits value, and zero,
// negative, and below-minimum values in each field, fail compiler construction with category invalid-argument. The
// diagnostic names the field, and no compiler is returned, so a zero value never silently means "use the default".
func TestLimitsBelowMinimum(t *testing.T) {
	// below returns the defaults with one field replaced by value.
	below := func(field string, value int) Limits {
		l := DefaultLimits()
		switch field {
		case "MaxProgramBytes":
			l.MaxProgramBytes = value
		case "MaxJSONDepth":
			l.MaxJSONDepth = value
		case "MaxExpressionDepth":
			l.MaxExpressionDepth = value
		}
		return l
	}

	// The zero value fails at its first field.
	c, err := NewCompiler(WithLimits(Limits{}))
	assert.Nil(t, c)
	d := requireDiagnostic(t, err, CategoryInvalidArgument)
	assert.Contains(t, d.Message, "MaxProgramBytes")

	// Each field fails with zero, a negative value, the smallest int, and one below its static limit.
	minimum := map[string]int{"MaxProgramBytes": 262144, "MaxJSONDepth": 64, "MaxExpressionDepth": 64}
	for field, least := range minimum {
		for _, value := range []int{0, -1, math.MinInt, least - 1} {
			t.Run(fmt.Sprintf("%s=%d", field, value), func(t *testing.T) {
				c, err := NewCompiler(WithLimits(below(field, value)))
				assert.Nil(t, c)
				d := requireDiagnostic(t, err, CategoryInvalidArgument)
				assert.Contains(t, d.Message, field)
				assert.Contains(t, d.Message, fmt.Sprint(least))
			})
		}

		// The static limit itself is valid.
		assert.Equal(t, DefaultLimits(), newTestCompiler(t, WithLimits(below(field, least))).Limits())
	}
}

// TestUnusableCompiler verifies that compile calls on a nil compiler and on a Compiler{} built without NewCompiler fail
// with category invalid-argument instead of panicking. Limits of a nil compiler are the zero value.
func TestUnusableCompiler(t *testing.T) {
	for name, c := range map[string]*Compiler{"nil": nil, "zero": {}} {
		t.Run(name, func(t *testing.T) {
			// Both compile operations reject the receiver.
			condition, err := compileCondition(c, appendixCondition)
			assert.Nil(t, condition)
			requireDiagnostic(t, err, CategoryInvalidArgument)
			transformation, err := compileTransformation(c, appendixTransformation)
			assert.Nil(t, transformation)
			requireDiagnostic(t, err, CategoryInvalidArgument)
		})
	}
	assert.Equal(t, Limits{}, (*Compiler)(nil).Limits())
}

// compileBoth compiles a valid condition program and a valid transformation program that declares version, both
// with the selection e, and returns both errors. Selection checks apply to both program kinds alike.
func compileBoth(t *testing.T, e sourcemapping.Engine, version string) (conditionErr, transformationErr error) {
	t.Helper()
	c := newTestCompiler(t)
	condition, conditionErr := c.CompileCondition(t.Context(), e, []byte(appendixCondition))
	if conditionErr != nil {
		assert.Nil(t, condition)
	}
	program := `{"version": "` + version + `", "rules": [{"target": "/a", "value": 1}]}`
	transformation, transformationErr := c.CompileTransformation(t.Context(), e, []byte(program))
	if transformationErr != nil {
		assert.Nil(t, transformation)
	}
	return conditionErr, transformationErr
}

// TestSupportedSelection verifies the scenarios "Supported selection" and "Later patch version": every 0.1.x version
// compiles when the program declares the same version, and both program kinds report the selected version and profile.
func TestSupportedSelection(t *testing.T) {
	c := newTestCompiler(t)
	for _, version := range []string{"0.1.0", "0.1.1", "0.1.42"} {
		t.Run(version, func(t *testing.T) {
			// The condition program reports the selection.
			e := engineWithVersion(version)
			condition, err := c.CompileCondition(t.Context(), e, []byte(appendixCondition))
			require.NoError(t, err)
			assert.Equal(t, version, condition.LanguageVersion())
			assert.Equal(t, DefaultProfileID, condition.ExecutionProfile())

			// The transformation program reports the selection.
			program := `{"version": "` + version + `", "rules": [{"target": "/a", "value": 1}]}`
			transformation, err := c.CompileTransformation(t.Context(), e, []byte(program))
			require.NoError(t, err)
			assert.Equal(t, version, transformation.LanguageVersion())
			assert.Equal(t, DefaultProfileID, transformation.ExecutionProfile())
		})
	}
}

// TestUnsupportedLanguage verifies the scenario "Unsupported language": an empty language and every language other
// than the exact, case-sensitive identifier ocg-sml fail both program kinds with category unsupported.
func TestUnsupportedLanguage(t *testing.T) {
	for _, language := range []string{"", "OCG-SML", "ocg-sml ", " ocg-sml", "cel", "ocg-sml-v1"} {
		t.Run(language, func(t *testing.T) {
			// Select the language with otherwise supported values.
			e := defaultEngine()
			e.Language = language
			conditionErr, transformationErr := compileBoth(t, e, "0.1.0")
			requireDiagnostic(t, conditionErr, CategoryUnsupported)
			requireDiagnostic(t, transformationErr, CategoryUnsupported)
		})
	}
}

// TestUnsupportedLanguageVersion verifies the scenarios "Unsupported language version" and "Malformed language
// version": every version other than 0.1.x fails both program kinds with category unsupported. This includes the
// empty string, the unpublished 0.0.x versions, other minor and major versions, and every form that is not a semantic
// version without leading zeros and suffixes. The program declares the same version, so only the selection decides.
func TestUnsupportedLanguageVersion(t *testing.T) {
	versions := []string{
		// Empty and unsupported versions.
		"", "0.0.0", "0.0.1", "0.2.0", "1.0.0", "1.1.0",
		// Malformed versions.
		"0.1", "0.1.0.0", "0.1.0-rc.1", "0.1.0+build", "00.1.0", "0.01.0", "0.1.01", "v0.1.0", " 0.1.0", "0.1.0\n",
		"0.1.-1", "0.1.x", "0.1.",
	}
	for _, version := range versions {
		t.Run(version, func(t *testing.T) {
			// Select the version and declare the same version in the transformation program.
			conditionErr, transformationErr := compileBoth(t, engineWithVersion(version), version)
			d := requireDiagnostic(t, conditionErr, CategoryUnsupported)
			assert.Empty(t, d.Program.Pointer)
			d = requireDiagnostic(t, transformationErr, CategoryUnsupported)
			assert.Empty(t, d.Program.Pointer)
		})
	}
}

// TestUnsupportedProfile verifies the scenarios "Unknown or empty execution profile" and "Case differs": an empty
// profile, an unknown profile, and the supported identifier in another case fail with category unsupported. The
// compiler never falls back to ocg-default-v1.
func TestUnsupportedProfile(t *testing.T) {
	for _, profile := range []string{"", "ocg-default-v2", "OCG-DEFAULT-V1", "ocg-default-v1 ", "ocg-custom-transformations"} {
		t.Run(profile, func(t *testing.T) {
			// Select the profile with otherwise supported values.
			e := defaultEngine()
			e.ExecutionProfile = profile
			conditionErr, transformationErr := compileBoth(t, e, "0.1.0")
			requireDiagnostic(t, conditionErr, CategoryUnsupported)
			requireDiagnostic(t, transformationErr, CategoryUnsupported)
		})
	}
}

// TestVersionMemberDiffersFromSelection verifies the scenario "Version member differs from the selection": the version
// member must equal the selected language version exactly, also when both are supported 0.1.x versions. The
// diagnostic points to the member version.
func TestVersionMemberDiffersFromSelection(t *testing.T) {
	c := newTestCompiler(t)
	cases := []struct {
		selected, declared string
	}{
		{"0.1.3", "0.1.0"},
		{"0.1.0", "0.1.3"},
		{"0.1.0", "0.1.00"},
		{"0.1.0", ""},
		{"0.1.0", "0.2.0"},
	}
	for _, tc := range cases {
		t.Run(tc.selected+"/"+tc.declared, func(t *testing.T) {
			// Declare a version that differs from the selection.
			program := `{"version": "` + tc.declared + `", "rules": [{"target": "/a", "value": 1}]}`
			compiled, err := c.CompileTransformation(t.Context(), engineWithVersion(tc.selected), []byte(program))
			assert.Nil(t, compiled)
			d := requireDiagnostic(t, err, CategoryUnsupported)
			assert.Equal(t, "/version", d.Program.Pointer)
		})
	}
}

// TestVersionMemberStructure verifies that a missing version member and a version member of another JSON type fail with
// category structure, because the language specification requires the member as a string.
func TestVersionMemberStructure(t *testing.T) {
	c := newTestCompiler(t)

	// A program without the member points to the root.
	_, err := compileTransformation(c, `{"rules": [{"target": "/a", "value": 1}]}`)
	d := requireDiagnostic(t, err, CategoryStructure)
	assert.Empty(t, d.Program.Pointer)

	// A member of another type points to the member.
	for _, version := range []string{`10`, `null`, `["0.1.0"]`, `{"v": "0.1.0"}`} {
		_, err := compileTransformation(c, `{"version": `+version+`, "rules": [{"target": "/a", "value": 1}]}`)
		d := requireDiagnostic(t, err, CategoryStructure)
		assert.Equal(t, "/version", d.Program.Pointer)
	}
}

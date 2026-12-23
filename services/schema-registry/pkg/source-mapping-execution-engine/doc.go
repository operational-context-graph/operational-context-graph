// Package sourcemappingexecutionengine compiles and executes source mapping programs. It evaluates conditions
// and applies transformations to source records as the source mapping language specification defines.
//
// # Diagnostics
//
// Every failure of the engine is a *[Diagnostic]. A diagnostic carries a [Category], a program [Location], and, during
// evaluation, the location of the failing item in the source record. Callers branch on the category with [errors.Is]
// and the exported sentinel of that category:
//
//	if errors.Is(err, sourcemappingexecutionengine.ErrCardinality) {
//		// More than one value was selected without collect.
//	}
//
// A diagnostic of category [CategoryCanceled] also matches the context error that ended the call, so
// errors.Is(err, context.Canceled) and errors.Is(err, context.DeadlineExceeded) work as callers expect.
//
// [Diagnostic] messages contain only engine-authored text, program locations, and program-derived names. They never
// contain source record values.
package sourcemappingexecutionengine

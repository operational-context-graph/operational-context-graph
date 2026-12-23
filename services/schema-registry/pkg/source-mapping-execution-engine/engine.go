package sourcemappingexecutionengine

// Engine parses source records and runs compiled programs against them. An Engine is immutable after construction and
// safe for concurrent use by multiple goroutines. No method takes a lock, and every call keeps its state private.
//
// The Engine holds no configuration in this version. It exists so that later versions can add runtime limits and
// options without changing the compiled program types. A [SourceRecord] is valid only with the Engine that parsed it.
//
// An Engine MUST be created with [NewEngine]. Calls on a nil Engine fail with a diagnostic of category
// invalid-argument.
type Engine struct{}

// NewEngine returns an engine that parses source records and runs compiled programs.
func NewEngine() *Engine {
	return &Engine{}
}

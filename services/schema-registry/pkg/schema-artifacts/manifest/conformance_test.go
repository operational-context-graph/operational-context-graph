package manifest_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gowebpki/jcs"
	schemaartifacts "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/artifact"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/manifest"
	sourcemapping "github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/source-mapping"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/pkg/schema-artifacts/strictjson"
	"github.com/operational-context-graph/operational-context-graph/services/schema-registry/test/shared/corpus"
	"github.com/stretchr/testify/require"
)

// TestReleaseCorpusValidSnapshots executes the retained release recipes through the public format validators.
func TestReleaseCorpusValidSnapshots(t *testing.T) {
	// Build complete byte-backed snapshots, including inherited selections and trusted predecessor history.
	set := corpus.LoadCorpus(t)
	for _, recipe := range set.Releases {
		t.Run(recipe.Name, func(t *testing.T) {
			m, c := buildCorpusRelease(t, set, recipe.Name)
			originalManifest, originalContext := corpusJSON(t, m), corpusContextJSON(t, c)
			// Check field validation, parse/validate equivalence, exact bytes, and conservative compatibility.
			require.NoError(t, m.Validate(c))
			parsed, err := manifest.Validate(m.Raw, c)
			require.NoError(t, err)
			require.Equal(t, m, parsed)
			if recipe.Parent != "" {
				changes, err := manifest.Diff(c.History[len(c.History)-1].Manifest, m, c)
				require.NoError(t, err)
				require.Equal(t, manifest.Compatibility(recipe.Compatibility), changes.Compatibility)
			}
			// Share the same manifest bytes and artifact context across validators to expose races and mutation.
			results := make(chan error, 8)
			var group sync.WaitGroup
			for range cap(results) {
				group.Go(func() {
					_, err := manifest.Validate(m.Raw, c)
					results <- err
				})
			}
			group.Wait()
			close(results)
			for err := range results {
				require.NoError(t, err)
			}
			// Verify every caller leaves the manifest, exact payload/resource bytes, and history unchanged.
			require.Equal(t, originalManifest, corpusJSON(t, m))
			require.Equal(t, originalContext, corpusContextJSON(t, c))
		})
	}

	// Resolve the initial candidates directly, preserving the deleted runner's multi-program format assertions.
	m, c := buildCorpusRelease(t, set, "multi-candidate")
	lineage := sourcemapping.Release{Version: m.SchemaVersion}
	var mappings []artifact.Artifact
	for _, a := range m.Artifacts {
		switch a.Kind {
		case artifact.KindSchema:
			lineage.Schemas = append(lineage.Schemas, sourcemapping.Schema{Type: a.Type, Revision: a.Revision, Class: a.SchemaClass})
		case artifact.KindSourceMapping:
			mappings = append(mappings, c.Artifacts[corpusKey(a)])
		}
	}
	resolved, err := sourcemapping.ValidateRelease(mappings, sourcemapping.ValidationContext{
		Version: m.SchemaVersion, Lineage: []sourcemapping.Release{lineage},
	})
	require.NoError(t, err)
	require.Len(t, resolved, 3)
	a, b, without := resolved[0], resolved[1], resolved[2]

	// Assert transformation order, shared resources, mixed targets, overlapping conditions, and optional condition absence.
	require.Equal(t, []string{"mapping-a", "mapping-b", "mapping-c"}, []string{a.Descriptor.ID, b.Descriptor.ID, without.Descriptor.ID})
	require.Equal(t, a.Source, b.Source)
	require.Equal(t, a.Source, without.Source)
	require.Len(t, a.Transformations, 4)
	require.Equal(t, []string{"entity", "edge", "identifier", "edge"}, []string{
		a.Transformations[0].Target.Type, a.Transformations[1].Target.Type,
		a.Transformations[2].Target.Type, a.Transformations[3].Target.Type,
	})
	require.Equal(t, "z.bin", a.Transformations[0].Program.Name)
	require.Equal(t, a.Transformations[1].Program, a.Transformations[3].Program)
	require.Len(t, mappings[0].Resources, 3)
	require.NotNil(t, a.Condition)
	require.NotNil(t, b.Condition)
	require.Equal(t, a.Condition.Digest, b.Condition.Digest, "identical opaque conditions may overlap")
	require.Nil(t, without.Condition)
}

// TestReleaseCorpusFailures checks every retained rejection recipe and its normative rule coverage.
func TestReleaseCorpusFailures(t *testing.T) {
	// Load the rule index and reject duplicate rules before executing the independently declared recipes.
	set, cases := corpus.LoadCorpus(t), corpus.LoadFailures(t)
	rules := map[string]bool{}
	for line := range strings.SplitSeq(string(corpus.ReadFixture(t, "README.md")), "\n") {
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		rule := strings.Split(line, "`")[1]
		require.False(t, rules[rule], "duplicate traceability rule %s", rule)
		rules[rule] = true
	}
	covered, seen := map[string]bool{}, map[string]bool{}
	for _, test := range cases {
		require.True(t, rules[test.Rule], "unknown traceability rule %s", test.Rule)
		covered[test.Rule] = true
		require.False(t, seen[test.ID], "duplicate case ID %s", test.ID)
		seen[test.ID] = true
		t.Run(test.ID, func(t *testing.T) {
			// Validate the baseline before introducing one defect, preserving integrity fields for later-phase failures.
			require.NotEmpty(t, test.ErrorContains)
			name := test.Release
			if name == "" {
				name = "multi-candidate"
			}
			m, c := buildCorpusRelease(t, set, name)
			_, err := manifest.Validate(m.Raw, c)
			require.NoError(t, err, "the unmodified fixture MUST pass every format phase")
			data := mutateCorpus(t, m, c, test)
			// Require the declared first failure, sentinel classification, and diagnostic substring.
			phase, err := corpusFailure(data, c)
			require.Error(t, err)
			require.Equal(t, test.Phase, phase)
			require.Equal(t, test.Classification, corpusClassification(err))
			require.ErrorContains(t, err, test.ErrorContains)
			// Repeat validation to require a stable complete diagnostic, not merely a matching substring.
			repeatedPhase, repeated := corpusFailure(data, c)
			require.Equal(t, phase, repeatedPhase)
			require.EqualError(t, repeated, err.Error())
			// Run bounded failures concurrently; byte and count stress recipes remain sequential to bound resource use.
			if test.Target != "profile" && test.Operation != "repeat" {
				originalContext, originalBytes := corpusContextJSON(t, c), slices.Clone(data)
				type outcome struct {
					phase string
					err   error
				}
				results := make(chan outcome, 8)
				var group sync.WaitGroup
				for range cap(results) {
					group.Go(func() {
						foundPhase, foundError := corpusFailure(data, c)
						results <- outcome{foundPhase, foundError}
					})
				}
				group.Wait()
				close(results)
				// Check concurrent rejection equivalence and ownership of exact bytes, artifacts, and trusted history.
				for result := range results {
					require.Equal(t, test.Phase, result.phase)
					require.EqualError(t, result.err, err.Error())
				}
				require.Equal(t, originalBytes, data)
				require.Equal(t, originalContext, corpusContextJSON(t, c))
			}
		})
	}
	// Enforce both directions of traceability so no retained rule silently loses its executable regression.
	require.Equal(t, rules, covered, "every normative rejection rule MUST have an invalid fixture")
}

// buildCorpusRelease computes integrity metadata and complete snapshots without storage or activation behavior.
func buildCorpusRelease(t testing.TB, set corpus.Corpus, name string) (manifest.Manifest, manifest.Context) {
	t.Helper()
	// Find the named recipe before constructing its release metadata and byte context.
	var recipe *corpus.Release
	for i := range set.Releases {
		if set.Releases[i].Name == name {
			recipe = &set.Releases[i]
		}
	}
	require.NotNil(t, recipe, "unknown corpus release %s", name)

	// Initialize release identity and provenance independently of the parser's wire representation.
	m := manifest.Manifest{
		Schema:        set.Schema,
		FormatVersion: manifest.FormatVersion,
		SchemaVersion: recipe.Version,
		Source:        manifest.Source{Repository: set.Source.Repository, Commit: set.Source.Commit},
	}
	c := manifest.Context{
		RegistryOrigin: set.Origin,
		Artifacts:      make(map[artifact.Dependency]artifact.Artifact),
	}
	if recipe.Parent != "" {
		// Inherit the complete predecessor snapshot and bind its exact canonical bytes into trusted history.
		parent, context := buildCorpusRelease(t, set, recipe.Parent)
		m.Artifacts = slices.Clone(parent.Artifacts)
		m.URICatalog = slices.Clone(parent.URICatalog)
		m.StorageCatalog = slices.Clone(parent.StorageCatalog)
		m.SchemaContextBindings = slices.Clone(parent.SchemaContextBindings)
		c.Artifacts = maps.Clone(context.Artifacts)
		c.History = append(
			slices.Clone(context.History),
			manifest.Release{Manifest: parent, Digest: corpusDigest(parent.Raw)},
		)
		m.PreviousRelease = &manifest.PreviousRelease{
			SchemaVersion:  parent.SchemaVersion,
			ManifestDigest: corpusDigest(parent.Raw),
		}
	}

	for _, definition := range recipe.Artifacts {
		// Load each new selection's inline or file-backed payload without normalizing its exact bytes.
		item := artifact.Artifact{
			Kind:                      artifact.Kind(definition.Kind),
			Type:                      definition.Type,
			Revision:                  definition.Revision,
			CreatedUnderSchemaVersion: recipe.Version,
			SchemaClass:               artifact.SchemaClass(definition.Class),
			TargetSchema:              definition.TargetVersion,
			PayloadBytes:              []byte(definition.Payload),
			Resources:                 []artifact.Resource{},
			Dependencies:              []artifact.Dependency{},
		}
		if definition.PayloadFile != "" {
			item.PayloadBytes = corpus.ReadFixture(t, definition.PayloadFile)
		}
		// Select the registered payload media type and compute byte metadata for payloads and named resources.
		mediaType := artifact.SchemaMediaType
		switch item.Kind {
		case artifact.KindContext:
			mediaType = artifact.ContextMediaType
		case artifact.KindSourceMapping:
			mediaType = sourcemapping.DescriptorMediaType
		}
		prefix := string(item.Kind) + "/" + item.Type + "/"
		item.Payload = corpusDescriptor(item.PayloadBytes, mediaType, prefix+"payload.json")
		item.CanonicalURI = set.Origin + "/v1/resources/" + prefix + item.Revision
		for _, resource := range definition.Resources {
			item.Resources = append(item.Resources, artifact.Resource{
				Name: resource.Name, Role: artifact.ResourceRole(resource.Role), Bytes: resource.Content,
				Descriptor: corpusDescriptor(resource.Content, resource.MediaType, prefix+resource.Name),
			})
		}
		// Resolve logical schema dependencies against selections already available in the complete snapshot.
		for _, dependency := range definition.Dependencies {
			var found bool
			for _, selected := range m.Artifacts {
				if selected.Kind == artifact.KindSchema && selected.Type == dependency {
					item.Dependencies = append(item.Dependencies, corpusKey(selected))
					found = true
				}
			}
			require.True(t, found, "fixture dependency %s is missing", dependency)
		}
		// Keep exact bytes in the context and add metadata-only selections, URI entries, stores, and context bindings.
		c.Artifacts[corpusKey(item)] = item
		m.Artifacts = append(m.Artifacts, item.Metadata())
		m.URICatalog = append(m.URICatalog, manifest.URIEntry{URI: item.CanonicalURI, ArtifactRevision: item.Revision})
		if len(definition.Stores) > 0 {
			stores := make([]manifest.Store, len(definition.Stores))
			for i, store := range definition.Stores {
				stores[i] = manifest.Store(store)
			}
			m.StorageCatalog = append(
				m.StorageCatalog,
				manifest.StorageEntry{Kind: artifact.KindSchema, ArtifactType: item.Type, Stores: stores},
			)
		}
		if len(definition.Contexts) > 0 {
			m.SchemaContextBindings = append(
				m.SchemaContextBindings,
				manifest.Binding{SchemaRevision: item.Revision, ContextRevisions: definition.Contexts},
			)
		}
	}
	changes := manifest.Changes{
		Compatibility:         manifest.CompatibilityInitial,
		Artifacts:             []manifest.ArtifactChange{},
		SchemaContextBindings: []manifest.BindingChange{},
		URICatalog:            []manifest.URIChange{},
		StorageCatalog:        []manifest.StorageChange{},
	}
	// Derive the predecessor difference when present and check the recipe's expected compatibility.
	if len(c.History) > 0 {
		var err error
		changes, err = manifest.Diff(c.History[len(c.History)-1].Manifest, m, c)
		require.NoError(t, err)
	}
	require.Equal(t, manifest.Compatibility(recipe.Compatibility), changes.Compatibility)
	m.Changes = &changes
	// Canonicalize the independent wire document and parse the authoritative metadata returned to callers.
	data, err := manifest.Canonicalize(corpusJSON(t, corpusDocument(m)))
	require.NoError(t, err)
	m, err = manifest.Parse(data)
	require.NoError(t, err)
	return m, c
}

// corpusKey identifies an exact selected artifact revision.
func corpusKey(a artifact.Artifact) artifact.Dependency {
	// Exclude release-specific fields so metadata selections and byte-backed artifacts share the same lookup key.
	return artifact.Dependency{Kind: a.Kind, Type: a.Type, Revision: a.Revision}
}

// corpusDigest computes integrity metadata from exact fixture bytes.
func corpusDigest(data []byte) string {
	// Hash the supplied bytes as-is, including empty content and any trailing newline.
	digest := sha256.Sum256(data)
	// Encode the hash using the registry's required algorithm prefix and lowercase hexadecimal spelling.
	return "sha-256:" + hex.EncodeToString(digest[:])
}

// corpusDescriptor binds fixture bytes to their media type and bundle path.
func corpusDescriptor(data []byte, mediaType, path string) artifact.Descriptor {
	// Bind the exact digest and byte count while retaining the caller's media type and bundle path.
	return artifact.Descriptor{MediaType: mediaType, Digest: corpusDigest(data), Size: int64(len(data)), BundlePath: path}
}

// corpusJSON serializes fixture state for independent wire construction and mutation detection.
func corpusJSON(t testing.TB, value any) []byte {
	t.Helper()
	// Serialize fixture state without canonicalizing it; callers decide whether canonical bytes are required.
	data, err := json.Marshal(value)
	// Stop at the calling test on unsupported fixture values rather than returning unusable mutation input.
	require.NoError(t, err)
	return data
}

// corpusContextJSON includes exact artifact bytes and trusted history despite the context's structured map keys.
func corpusContextJSON(t testing.TB, c manifest.Context) []byte {
	t.Helper()
	// Replace structured map keys with unique textual coordinates that encoding/json can serialize deterministically.
	values := make(map[string]artifact.Artifact, len(c.Artifacts))
	for key, bound := range c.Artifacts {
		values[fmt.Sprintf("%s/%s/%s", key.Kind, key.Type, key.Revision)] = bound
	}
	// Snapshot the origin, complete byte-backed artifacts, and trusted history for later mutation comparisons.
	return corpusJSON(t, []any{c.RegistryOrigin, values, c.History})
}

// corpusDocument spells the manifest wire contract independently of parser field names.
func corpusDocument(m manifest.Manifest) map[string]any {
	// Spell descriptor field names explicitly instead of relying on the production structs' JSON representation.
	descriptor := func(d artifact.Descriptor) map[string]any {
		return map[string]any{"mediaType": d.MediaType, "digest": d.Digest, "size": d.Size, "bundlePath": d.BundlePath}
	}
	// Build non-null wire arrays and strip payload/resource bytes from each artifact's metadata representation.
	artifacts, bindings, uris, storage := []any{}, []any{}, []any{}, []any{}
	for _, a := range m.Artifacts {
		resources, dependencies := []any{}, []any{}
		for _, r := range a.Resources {
			d := descriptor(r.Descriptor)
			d["name"], d["role"] = r.Name, r.Role
			resources = append(resources, d)
		}
		for _, d := range a.Dependencies {
			dependencies = append(
				dependencies,
				map[string]any{"kind": d.Kind, "artifactType": d.Type, "artifactRevision": d.Revision},
			)
		}
		item := map[string]any{
			"kind":                      a.Kind,
			"artifactType":              a.Type,
			"artifactRevision":          a.Revision,
			"createdUnderSchemaVersion": a.CreatedUnderSchemaVersion,
			"canonicalUri":              a.CanonicalURI,
			"payload":                   descriptor(a.Payload),
			"resources":                 resources,
			"dependencies":              dependencies,
		}
		// Include kind-specific fields and publisher extensions only when the artifact declares them.
		if a.SchemaClass != "" {
			item["schemaClass"] = a.SchemaClass
		}
		if a.TargetSchema != "" {
			item["targetSchemaVersion"] = a.TargetSchema
		}
		if a.Extensions != nil {
			item["extensions"] = a.Extensions
		}
		artifacts = append(artifacts, item)
	}
	// Translate context bindings, URI ownership, and logical store assignments without changing their order.
	for _, b := range m.SchemaContextBindings {
		bindings = append(bindings, map[string]any{"schemaRevision": b.SchemaRevision, "contextRevisions": b.ContextRevisions})
	}
	for _, u := range m.URICatalog {
		entry := map[string]any{"uri": u.URI, "artifactRevision": u.ArtifactRevision}
		if u.Resource != "" {
			entry["resource"] = u.Resource
		}
		uris = append(uris, entry)
	}
	for _, s := range m.StorageCatalog {
		storage = append(storage, map[string]any{"kind": s.Kind, "artifactType": s.ArtifactType, "stores": s.Stores})
	}
	doc := map[string]any{
		"$schema":               m.Schema,
		"formatVersion":         m.FormatVersion,
		"schemaVersion":         m.SchemaVersion,
		"previousRelease":       nil,
		"source":                map[string]any{"repository": m.Source.Repository, "commit": m.Source.Commit},
		"artifacts":             artifacts,
		"schemaContextBindings": bindings,
		"uriCatalog":            uris,
		"storageCatalog":        storage,
	}
	// Preserve explicit null for the initial predecessor and add declared predecessor and change metadata when present.
	if m.PreviousRelease != nil {
		doc["previousRelease"] = map[string]any{
			"schemaVersion":  m.PreviousRelease.SchemaVersion,
			"manifestDigest": m.PreviousRelease.ManifestDigest,
		}
	}
	if m.Changes != nil {
		c := m.Changes
		doc["changes"] = map[string]any{
			"compatibility":         c.Compatibility,
			"artifacts":             c.Artifacts,
			"schemaContextBindings": c.SchemaContextBindings,
			"uriCatalog":            c.URICatalog,
			"storageCatalog":        c.StorageCatalog,
		}
	}
	return doc
}

// corpusFailure reports only retained format boundaries, without serviceability or generated-response size checks.
func corpusFailure(data []byte, c manifest.Context) (string, error) {
	// Stop at structural parsing failures before attempting byte, reference, history, or compatibility validation.
	m, err := manifest.Parse(data)
	if err != nil {
		return "parse", err
	}
	// Resolve the complete closure only after parsing succeeds, retaining the original error chain.
	if err := m.Validate(c); err != nil {
		return "closure", err
	}
	// Report acceptance only when both retained format boundaries succeed.
	return "accepted", nil
}

// corpusClassification checks specific wrapped strict JSON causes before their broader manifest sentinel.
func corpusClassification(err error) string {
	// Match wrapped sentinels in precedence order so a broad manifest error does not hide a specific JSON failure.
	for _, candidate := range []struct {
		name     string
		sentinel error
	}{
		{"duplicate-member", strictjson.ErrDuplicate},
		{"byte-limit", strictjson.ErrTooLarge},
		{"depth-limit", strictjson.ErrDepth},
		{"member-limit", strictjson.ErrObjectMembers},
		{"array-limit", strictjson.ErrArrayEntries},
		{"string-limit", strictjson.ErrStringTooLarge},
		{"number", strictjson.ErrNumber},
		{"invalid-manifest", manifest.ErrInvalid},
		{"malformed-json", strictjson.ErrMalformed},
	} {
		if errors.Is(err, candidate.sentinel) {
			return candidate.name
		}
	}
	// Leave unknown causes explicit so the recipe's classification assertion rejects unrecognized validation errors.
	return "unclassified"
}

// mutateCorpusJSON applies one declarative mutation using object keys and zero-based array indices.
func mutateCorpusJSON(t testing.TB, doc map[string]any, path, operation string, value any) {
	t.Helper()
	// Traverse every path segment except the final field, interpreting array segments as zero-based indices.
	parts := strings.Split(path, "/")
	var current any = doc
	for _, part := range parts[:len(parts)-1] {
		switch node := current.(type) {
		case map[string]any:
			current = node[part]
		case []any:
			i, err := strconv.Atoi(part)
			require.NoError(t, err)
			current = node[i]
		default:
			t.Fatalf("invalid corpus path %s", path)
		}
	}
	// Require an object parent before applying the operation to its final named field.
	object, ok := current.(map[string]any)
	require.True(t, ok, "corpus path must end in an object field: %s", path)
	key := parts[len(parts)-1]
	switch operation {
	case "set":
		object[key] = value
	case "delete":
		delete(object, key)
	case "duplicate":
		array := object[key].([]any)
		object[key] = append(array, array[0])
	case "append":
		object[key] = append(object[key].([]any), value)
	case "repeat":
		// Expand one existing entry to the recipe's count to exercise collection boundaries deterministically.
		original := object[key].([]any)[0]
		values := make([]any, int(value.(float64)))
		for i := range values {
			values[i] = original
		}
		object[key] = values
	case "string":
		// Use ASCII so the requested character count also defines the exact UTF-8 byte count.
		object[key] = strings.Repeat("a", int(value.(float64)))
	case "uri":
		// Retain an absolute URI prefix while expanding its suffix to the requested total byte length.
		const prefix = "https://example.test/"
		object[key] = prefix + strings.Repeat("a", int(value.(float64))-len(prefix))
	case "reverse":
		slices.Reverse(object[key].([]any))
	default:
		t.Fatalf("unknown corpus operation %s", operation)
	}
}

// mutateCorpus preserves structural validity and byte metadata when a recipe targets closure validation.
func mutateCorpus(t testing.TB, m manifest.Manifest, c manifest.Context, test corpus.FailureCase) []byte {
	t.Helper()
	// Locate the requested artifact, using the later mapping candidate when a recipe omits its artifact name.
	name := test.Artifact
	if name == "" {
		name = "mapping-b"
	}
	var key artifact.Dependency
	for _, a := range m.Artifacts {
		if a.Type == name {
			key = corpusKey(a)
		}
	}
	item, found := c.Artifacts[key]
	require.True(t, found, "fixture artifact %s is missing", name)
	doc := corpusDocument(m)
	// Decode the independent wire representation so every mutable array uses []any elements.
	require.NoError(t, json.Unmarshal(corpusJSON(t, doc), &doc))
	switch test.Target {
	case "release-version":
		// Keep newly created selections synchronized so the changed version reaches compatibility validation.
		original := m.SchemaVersion
		m.SchemaVersion = test.Value.(string)
		for i := range m.Artifacts {
			a := &m.Artifacts[i]
			if a.CreatedUnderSchemaVersion == original {
				a.CreatedUnderSchemaVersion = m.SchemaVersion
				bound := c.Artifacts[corpusKey(*a)]
				bound.CreatedUnderSchemaVersion = m.SchemaVersion
				c.Artifacts[corpusKey(*a)] = bound
			}
		}
		doc = corpusDocument(m)
	case "manifest":
		// Alter only the wire manifest to expose structural defects or disagreement with the supplied byte context.
		mutateCorpusJSON(t, doc, test.Path, test.Operation, test.Value)
	case "payload", "payload-bytes":
		// Mutate parsed descriptor fields or replace payload bytes directly, depending on the recipe's target.
		if test.Target == "payload" {
			var payload map[string]any
			require.NoError(t, json.Unmarshal(item.PayloadBytes, &payload))
			mutateCorpusJSON(t, payload, test.Path, test.Operation, test.Value)
			item.PayloadBytes = corpusJSON(t, payload)
		} else {
			item.PayloadBytes = []byte(test.Value.(string))
		}
		// Refresh integrity metadata and both selections so payload-format defects survive earlier byte checks.
		item.Payload = corpusDescriptor(item.PayloadBytes, item.Payload.MediaType, item.Payload.BundlePath)
		c.Artifacts[key] = item
		for i, a := range m.Artifacts {
			if corpusKey(a) == key {
				m.Artifacts[i] = item.Metadata()
			}
		}
		doc = corpusDocument(m)
	case "bound":
		// Change the selected metadata and require the modified manifest to remain structurally valid.
		for i, a := range m.Artifacts {
			if corpusKey(a) == key {
				mutateCorpusJSON(t, doc, fmt.Sprintf("artifacts/%d/%s", i, test.Path), test.Operation, test.Value)
			}
		}
		encoded, err := jcs.Transform(corpusJSON(t, doc))
		require.NoError(t, err)
		parsed, err := manifest.Parse(encoded)
		require.NoError(t, err, "bound mutations MUST pass structural validation")
		// Reattach unchanged payload and matching resource bytes to isolate semantic metadata validation failures.
		for _, a := range parsed.Artifacts {
			if corpusKey(a) != key {
				continue
			}
			a.PayloadBytes = item.PayloadBytes
			for i := range a.Resources {
				for _, r := range item.Resources {
					if a.Resources[i].Name == r.Name {
						a.Resources[i].Bytes = r.Bytes
					}
				}
			}
			c.Artifacts[key] = a
		}
	case "missing-bytes":
		// Remove the byte-backed artifact while retaining its manifest selection to exercise closure availability checks.
		delete(c.Artifacts, key)
	case "corrupt-resource":
		// Replace resource bytes without refreshing the descriptor, preserving the intended integrity mismatch.
		item.Resources = slices.Clone(item.Resources)
		item.Resources[0].Bytes = []byte("corrupt")
		c.Artifacts[key] = item
	case "raw":
		// Return deliberately malformed or noncanonical bytes directly so later serialization cannot repair the defect.
		switch test.Operation {
		case "bom":
			return append([]byte{0xef, 0xbb, 0xbf}, m.Raw...)
		case "newline":
			return append(slices.Clone(m.Raw), '\n')
		case "duplicate":
			return append([]byte(`{"schemaVersion":"1.0.0",`), m.Raw[1:]...)
		case "empty":
			return nil
		case "utf8":
			return []byte{'{', '"', 0xff, '"', ':', '1', '}'}
		default:
			t.Fatalf("unknown raw fixture operation %s", test.Operation)
		}
	case "profile":
		// Construct one-over JSON profile inputs independently of the manifest's semantic field constraints.
		switch test.Operation {
		case "members":
			// Use distinct namespaced keys so object breadth, rather than duplicate or extension names, triggers rejection.
			members := map[string]any{}
			for i := range schemaartifacts.MaxObjectMembers + 1 {
				members[fmt.Sprintf("org.example.member%d", i)] = true
			}
			doc["extensions"] = members
		case "depth":
			// Add nested arrays beneath extensions until the complete document exceeds the permitted nesting depth.
			var nested any = true
			for range schemaartifacts.MaxJSONDepth {
				nested = []any{nested}
			}
			doc["extensions"] = map[string]any{"org.example.deep": nested}
		case "array":
			// Exceed the array bound before catalog entry shapes become relevant.
			doc["uriCatalog"] = make([]any, schemaartifacts.MaxArrayEntries+1)
		case "string":
			// Exceed the string byte limit with ASCII content inside an otherwise namespaced extension.
			doc["extensions"] = map[string]any{"org.example.long": strings.Repeat("a", schemaartifacts.MaxJSONStringBytes+1)}
		case "bytes":
			// Return oversized raw input to verify byte admission precedes JSON syntax checks.
			return []byte(strings.Repeat(" ", schemaartifacts.MaxArtifactBytes+1))
		default:
			t.Fatalf("unknown profile operation %s", test.Operation)
		}
	default:
		t.Fatalf("unknown corpus target %s", test.Target)
	}
	// Canonicalize every non-raw mutation so incidental member ordering cannot mask the recipe's intended failure.
	data, err := jcs.Transform(corpusJSON(t, doc))
	require.NoError(t, err)
	return data
}

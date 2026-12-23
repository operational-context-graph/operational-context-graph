# Source Mapping Language Specification v0.1.0

The _source mapping language_ defines how a source mapping transforms a record from a source system into records of the
canonical data model of the _Operational Context Graph (OCG)_. A source mapping is a schema artifact in the Schema
Registry. Its transformation logic is written in a specific language. The _Operational Context Graph_ provides a small,
declarative, domain-specific language (DSL) built on JSON as a default. This document specifies the syntax and the
semantics of programs written in this language. It states which behavior a program has, independent of the software that
runs it.

## Related documents

- [Source Mapping Descriptor Specification v0.1.0](source-mapping-descriptor-v0.1.0.md)

## Conformance language

The keywords MUST, MUST NOT, SHOULD, SHOULD NOT, and MAY have the meaning defined in
[RFC 2119](https://www.rfc-editor.org/info/rfc2119) and [RFC 8174](https://www.rfc-editor.org/info/rfc8174) when they
appear in uppercase.

A _conforming program_ satisfies every rule of this document that applies to programs. An _execution engine_ is any
software that compiles and evaluates programs. A _conforming engine_ rejects every non-conforming program with a
corresponding diagnostic and produces the results this document defines for every conforming program.

## Terms

| Term | Meaning |
| --- | --- |
| Source record | The JSON document that a source system produced. It is the input of a source mapping. |
| Canonical record | A JSON document that conforms to a canonical schema, for example an entity or an edge. It is the output of a transformation program. |
| Condition program | A program that decides whether a source mapping applies to a source record. |
| Transformation program | A program that builds canonical records from a source record. |
| Rule | One instruction of a transformation program. A rule assigns one value to one target location. |
| Target | The location in the canonical record where a rule assigns its value. |
| Selector | A JSONPath query that selects values from the source record. |
| Expression | A Common Expression Language (CEL) expression that computes a value or a boolean. |
| Transform step | A call of a function that the execution profile defines. |
| Execution profile | A named and immutable definition of the built-in functions that programs can call. |
| Whitespace | A space (`U+0020`), a horizontal tab (`U+0009`), a line feed (`U+000A`), or a carriage return (`U+000D`). These are the whitespace characters of JSON text in [RFC 8259](https://www.rfc-editor.org/info/rfc8259) and the blank space of [RFC 9535](https://www.rfc-editor.org/info/rfc9535). The Unicode `White_Space` property is broader. |

## Language overview

A source mapping consists of a [descriptor](source-mapping-descriptor-v0.1.0.md) and its programs. The descriptor holds
metadata and references. The programs hold the transformation logic. The language defines two kinds of programs:

- A **condition program** is a single CEL expression in a text file. It evaluates to a boolean. When the result is
  `false`, the source mapping does not apply to the source record.
- A **transformation program** is a JSON document. It defines an ordered list of rules. Each rule assigns one value to
  one target location in a new canonical record. A transformation program can also define a `forEach` selector that
  produces one canonical record for each selected value.

The source mapping language builds upon existing standards:

| Building block | Standard | Use in the language |
| --- | --- | --- |
| JSON documents | [RFC 8259](https://www.rfc-editor.org/info/rfc8259) | Syntax of transformation programs, data model of source records and canonical records |
| Selectors | [RFC 9535: JSONPath](https://www.rfc-editor.org/info/rfc9535) | Select values from the source record |
| Targets | [RFC 6901: JSON Pointer](https://www.rfc-editor.org/info/rfc6901) | Identify the location of a value in the canonical record |
| Expressions | [Common Expression Language (CEL)](https://cel.dev/) | Conditions and computed values |

The following transformation program maps a source record to a canonical `device` entity. Each rule assigns one target.
The rule shows where its value comes from. The full example for this transformation program including a full description
of the source record and the produced canonical record is available in [Appendix A](#appendix-a-complete-example).

```json
{
  "$schema": "https://operational-context-graph.dev/schemas/source-mapping-language-0.1.0.json",
  "version": "0.1.0",
  "rules": [
    {"target": "/entityType", "value": "device"},
    {"target": "/identifiers", "value": [{"type": "serial-number"}]},
    {"target": "/identifiers/0/value", "from": "$.asset.serial_no"},
    {"target": "/name", "from": "$.asset.hostname"},
    {"target": "/temperature/value", "cel": "(double(source.asset.temperature_f) - 32.0) * 5.0 / 9.0"},
    {"target": "/temperature/unit", "value": "Cel"},
    {"target": "/observedAt", "from": "$.observed_at", "transform": {"name": "rfc3339-utc"}},
    {"target": "/source/system", "value": "example-cmdb"},
    {"target": "/additionalProperties", "from": "$.labels"}
  ]
}
```

The function `rfc3339-utc` is an illustrative example for a built-in function of an execution engine that an execution
profile defines. This document does not define what built-in functions are available.
See [Transformation steps](#transformation-steps).

### Design principles

The language design follows these principles:

- Declarative: A program states what each target contains. It has no loops, no user-defined functions, no variables,
  and no recursion.
- Static: Every target and every selector is a literal in the program text. A tool can determine which source
  locations feed which targets without running the program.
- Deterministic: The same program, source record, and execution profile always produce the same canonical records.
  The language has no access to a clock, random numbers, the network, files, or the environment.
- Value-based: Programs construct new JSON values. They never modify the source record, and the output never shares
  structure with the source record.
- Explicit about absence: A missing value and a JSON `null` are different. Defaults, omission, and errors for missing
  values are explicit in the program.
- Extensible by execution profile: The language does not define conversion functions. An execution profile adds them
  without a change to the language.

## Language identification and versioning

The `engine` object of the [source mapping descriptor](source-mapping-descriptor-v0.1.0.md) identifies the language of
its programs:

```json
{
  "engine": {
    "language": "ocg-sml",
    "languageVersion": "0.1.0",
    "executionProfile": "ocg-custom-transformations"
  },
  "programs": {
    "condition": {
      "programRef": "example-cmdb-device-condition.cel",
      "programDigest": "sha-256:14c45..."
    },
    "transformations": [
      {
        "cardinality": "one",
        "targetSchema": {"id": "device", "version": "2.4.0"},
        "programRef": "example-cmdb-device-transformation.json",
        "programDigest": "sha-256:1ca92..."
      }
    ]
  }
}
```

The descriptor fields have these meanings for this language:

| Field | Value | Meaning |
| --- | --- | --- |
| `engine.language` | `ocg-sml` | Selects this language, the _OCG Source Mapping Language_ |
| `engine.languageVersion` | `MAJOR.MINOR.PATCH` | Selects the language version that defines the program semantics |
| `engine.executionProfile` | Profile identifier | Selects the functions that programs can call |

The condition program and all transformation programs of one source mapping use the same language version and the same
execution profile.

File names and extensions of programs have no meaning for the language. All transformation programs SHOULD use the
standard `.json` extension as they are JSON documents. Because the file of a condition program contains plain CEL text,
this document recommends the extension `.cel` for all condition programs.

### Language version

The language version follows [semantic versioning](https://semver.org/):

- A `PATCH` increment clarifies the specification. It does not change the behavior of any conforming program.
- A `MINOR` increment adds optional members, CEL constructs, or other features. Every conforming program of an earlier
  `MINOR` version of the same `MAJOR` version keeps its behavior.
- A `MAJOR` increment can change or remove behavior.

A transformation program declares its language version in the `version` member. The value MUST equal
`engine.languageVersion` of the descriptor that references the program. A condition program has no version member and
uses `engine.languageVersion`.

An execution engine MUST reject a program whose language version it does not support. An engine that supports version
`MAJOR.MINOR.0` MUST evaluate every program of the versions `MAJOR.0.0` through `MAJOR.MINOR.*` with the semantics of
that version. A program MUST NOT use a feature that a later version introduces. A conforming engine rejects such a
program.

### Execution profile identifier

The execution profile identifier is an opaque string. The language does not interpret it. A profile identifier names a
definition that never changes. A change of any function behavior creates a new identifier. An engine that does not
implement the requested profile MUST reject the programs. It MUST NOT use a different profile instead.

### Media types

The descriptor requires every program resource to declare a media type. The source mapping language defines one media
type for each of its two syntaxes:

| Syntax | Media type | Content |
| --- | --- | --- |
| JSON | `application/vnd.apeiro.ocg.sml.v1+json` | A JSON document as [Text rules](#text-rules) defines. Every transformation program has this syntax. |
| CEL text | `text/vnd.apeiro.ocg.cel.v1` | One CEL expression as text as [Condition program](#condition-program) defines. Every condition program has this syntax. |

The resource of a program in JSON syntax SHOULD declare the first media type. The resource of a program in CEL text
syntax SHOULD declare the second media type. The suffix `+json` lets generic tools recognize the first as JSON. The
content of a CEL text program is always UTF-8. Its media type SHOULD NOT have a `charset` parameter. When it has one,
the value MUST be `utf-8`.

The media type is metadata of the resource, not part of the program. It does not say whether a resource is a condition
program or a transformation program. The position of the program in the descriptor says that. The `engine` object selects
the language, its version, and the meaning of the CEL variables, as the descriptor specification defines. An execution
engine MUST NOT use the media type to select the language, the language version, or the kind of program. An engine MUST
NOT reject a program only because its resource declares a different media type.

The `v1` in these names is the generation of the media type family. It is not the language version. The language version
is in the `engine` object and in the `version` member of a transformation program. The media types are in the vendor
tree. This document does not register them with IANA.

## Data model

All inputs and outputs of the language are JSON values as defined in [RFC 8259](https://www.rfc-editor.org/info/rfc8259).
A JSON value is an object, an array, a string, a number, `true`, `false`, or `null`.

- The order of members in an object has no meaning. The order of elements in an array has meaning.
- A string is a sequence of Unicode scalar values. See [Valid strings](#valid-strings).
- A number is an arbitrary-precision decimal value. The language does not limit its magnitude or precision. Expressions
  limit it. See [Numbers in expressions](#numbers-in-expressions).
- The language has no implicit conversions between JSON types. Expressions compare an `int` and a `double` by value,
  within the type checking rules of [Numbers in expressions](#numbers-in-expressions).

### Valid strings

[RFC 8259](https://www.rfc-editor.org/info/rfc8259) allows a JSON string to contain an escape sequence for a surrogate
code point, such as `\ud800`. A surrogate is not a Unicode scalar value. The source mapping language therefore restricts
these escapes. A `\u` escape of a high surrogate (`U+D800` to `U+DBFF`) is valid only when a `\u` escape of a low
surrogate (`U+DC00` to `U+DFFF`) follows it immediately. The pair denotes one scalar value above `U+FFFF`, for example
`\ud83d\ude00` for `U+1F600`. Every other `\u` escape of a surrogate is a _lone surrogate_ and is invalid. A UTF-8
encoding of a surrogate is ill-formed and is also invalid.

This rule applies to all JSON text of the source mapping language: the member names and string values of programs and of
source records. An execution engine MUST reject a transformation program that contains a lone surrogate. It MUST fail
the evaluation of a source mapping when the source record contains one. The engine MUST NOT replace a lone surrogate
with `U+FFFD` or with any other character. I-JSON ([RFC 7493, section 2.1](https://www.rfc-editor.org/info/rfc7493)),
which the descriptor already requires, contains the same restriction for surrogates. The source mapping language does
not restrict noncharacters.

The rule keeps every string encodable in UTF-8. It also keeps comparison, ordering, and output of strings the same in
every execution engine, whatever its internal string type. Selectors follow the same rule in the `\u` escapes of quoted
names, as RFC 9535 defines. CEL string literals cannot express a surrogate, so they need no extra rule.

### Missing and null

A value can be _missing_. A missing value is the result of a selector that selects no value. A missing value is not a
JSON value. It never appears in a canonical record. A JSON `null` is a present value.

The language treats these cases as present values: `null`, `false`, `0`, the empty string, the empty array, and the
empty object. Only a selector that selects nothing produces a missing value.

### Value semantics

A value that a rule assigns is a copy. A later change to the canonical record never changes the source record, a
literal in the program, or another value in the canonical record. A program cannot create aliases.

An execution engine MUST NOT change the mathematical value of a number that a rule copies from the source record or from
a literal. An engine SHOULD preserve the original number token, for example `1.10` or `1e3`. Consumers MUST NOT rely on
the lexical form of a number.

### Evaluation context

A program has two inputs: the source record and, in a program with `forEach`, the current item. Selectors and expressions
refer to these inputs with different syntax.

| Input | In selectors | In expressions |
| --- | --- | --- |
| Source record | The root identifier `$` in `from` and `forEach.from` | The variable `source` |
| Current item | The root identifier `$` in `fromItem` | The variable `item` |

In a selector, `$` is the [JSONPath](https://www.rfc-editor.org/info/rfc9535) root identifier. It refers to the value
that the selector evaluates against. The member that contains the selector decides this value. For example,
`"from": "$.asset.serial_no"` reads from the source record. `"fromItem": "$.name"` reads from the current item.

In an expression, `source` and `item` are CEL variables. CEL has no `$` syntax. `item` exists only in a program with
`forEach`. A selector never uses the names `source` or `item`, and an expression never uses `$`.

The following two rules read the same value:

```text
{"target": "/name", "from": "$.asset.hostname"}
{"target": "/name", "cel": "source.asset.hostname"}
```

The first rule is a selector. It distinguishes a missing value from `null`, and it supports `default`, `required`, and
`collect` modifiers. The second rule is an expression. It fails when the member is missing. Use a selector to copy a
value and an  expression to compute one.

## Program documents

### Text rules

Every program is a UTF-8 text file without a byte order mark.

A transformation program is a JSON document as defined in [RFC 8259](https://www.rfc-editor.org/info/rfc8259).
The following rules apply to it:

- A JSON object MUST NOT contain duplicate member names. An execution engine MUST reject a document with duplicate
  member names.
- An object MUST contain only the members that this specification defines for it. An engine MUST reject unknown members.
- Member names that start with `$` are reserved for the source mapping language. This version defines only `$schema`.
- A member of the wrong JSON type is an error.

A tool can format a transformation program as any valid JSON text. Whitespace and the order of members have no meaning.
Rules are the exception. The order of the elements in the `rules` array has meaning.

### Static limits

Every conforming execution engine MUST accept a program that satisfies these limits:

| Limit | Value |
| --- | --- |
| Size of a program file | 262,144 bytes (256 KiB) |
| Nesting depth of JSON values in a program | 64 levels |
| Nesting depth of the syntax tree of one expression | 64 levels |

An execution engine MAY accept larger programs. An execution engine MUST reject a program that exceeds its limit with a
corresponding diagnostic. Limits for evaluation of a source mapping program, such as time, memory, and output size, are
not part of the language specification. An execution engine implementation defines what evaluation aspects it limits and
reports their violation with corresponding diagnostics.

### Condition program

A condition program contains exactly one CEL expression. The expression can span several lines. It can contain CEL
comments that start with `//`. The program has no other syntax.

The expression:

- MUST satisfy all rules for [Expressions](#expressions).
- MUST be able to read the variable `source`. It MUST NOT reference `item`.
- MUST evaluate to a boolean.

The example expression below defines a valid CEL expression in the context of a condition program.

```cel
has(source.asset.serial_no) && source.asset.serial_no != ''
```

The source mapping applies to a source record when the expression evaluates to `true`. When it evaluates to `false`,
the source mapping produces no canonical records. When the descriptor has no condition program, the source mapping
applies to every source record of its source schema.

When the expression fails or does not evaluate to a boolean, an execution engine MUST fail the evaluation of the source
mapping with a corresponding diagnostic. An execution engine MUST NOT treat a failed condition as `false`.

### Transformation program

A transformation program is a JSON object with these members:

| Member | JSON type | Required | Description |
| --- | --- | --- | --- |
| `$schema` | string | No | URI of the JSON Schema of the program. It has no effect on evaluation. |
| `version` | string | Yes | Language version of the program, for example `0.1.0` |
| `onMissing` | string | No | `error` or `skip`. The default is `error`. It defines the default handling of missing values. |
| `forEach` | object | No | Produces one canonical record for each selected value. See [Iteration with `forEach`](#iteration-with-foreach). |
| `rules` | array | Yes | Ordered list of one or more rules |

A transformation program that has a `forEach` member produces zero or more canonical records. The source mapping
descriptor MUST reference it with `cardinality: many`. A transformation program without a `forEach` member produces
exactly one canonical record. The source mapping descriptor MUST reference it with `cardinality: one`.

### Rules

A rule is a JSON object with these members:

| Member | JSON type | Description |
| --- | --- | --- |
| `target` | string | Required. A non-root JSON Pointer to the target location in the canonical record |
| `value` | any JSON value | Source of the value: a JSON literal |
| `from` | string | Source of the value: a selector that reads from the source record |
| `fromItem` | string | Source of the value: a selector that reads from `item` |
| `cel` | string | Source of the value: a CEL expression |
| `when` | string | A CEL expression that decides whether the rule applies |
| `required` | boolean | Overrides `onMissing` for this rule |
| `default` | any JSON value | Value that the rule uses when the selector selects nothing |
| `collect` | boolean | Collects all selected values into an array |
| `transform` | object | One transformation step. See [Transformation step syntax](#syntax). |
| `transformChain` | array | An ordered list of one or more transformation steps. See [Transformation step syntax](#syntax). |

A rule MUST contain a `target`. A rule MUST contain exactly one of `value`, `from`, `fromItem`, and `cel`. These members
are the _value sources_ of the rule. The presence of the member selects the value source. A rule with `"value": null`
has the value source `value`.

The remaining members modify the rule. The following table shows which modifiers a _value source_ accepts:

| Modifier | `value` | `from`, `fromItem` | `cel` |
| --- | --- | --- | --- |
| `when` | Allowed | Allowed | Allowed |
| `transform`, `transformChain` | Allowed | Allowed | Allowed |
| `required` | Not allowed | Allowed. `true` is not allowed with `default` or `collect`. | Not allowed |
| `default` | Not allowed | Allowed, except with `collect` and with `required: true` | Not allowed |
| `collect` | Not allowed | Allowed, except with `default` and with `required: true` | Not allowed |

A rule MUST NOT contain both `transform` and `transformChain`.

A rule MUST NOT contain `"required": true` together with `default`. A default replaces a missing value, so the rule
could never fail. A rule MUST NOT contain `"required": true` together with `collect`. A rule with `collect` never has
a missing value, because it assigns an empty array when the selector selects nothing, so the rule could never fail.
A rule can contain `"required": false` together with `default` or `collect`. The `required` member has no effect then.
An execution engine MUST reject a rule that violates one of these constraints at compilation with a corresponding
diagnostic.

A rule that uses `fromItem` is valid only in a program that has a `forEach` member.

### Iteration with `forEach`

The `forEach` member makes a transformation program produce one canonical record for each value that a selector selects.
It is an object with these members:

| Member | JSON type | Required | Description |
| --- | --- | --- | --- |
| `from` | string | Yes | A selector that reads from the source record. Each selected value is an _item_. |
| `when` | string | No | A CEL expression that decides whether the item produces a record |

```json
{
  "version": "0.1.0",
  "forEach": {
    "from": "$.interfaces[*]",
    "when": "has(item.enabled) && item.enabled"
  },
  "rules": [
    {"target": "/edgeType", "value": "has-interface"},
    {"target": "/from/serialNumber", "from": "$.asset.serial_no"},
    {"target": "/to/name", "fromItem": "$.name"},
    {"target": "/to/speedMbps", "fromItem": "$.speed_mbps", "required": false}
  ]
}
```

The evaluation of a transformation program with `forEach` follows these steps:

1. Select the items with `forEach.from`. The selector can select zero, one, or many values. Selecting zero values is not
   an error. The program then produces zero records.
2. For each item, in selection order, evaluate `forEach.when` with `source` and `item`. When the result is `false`,
   skip the item and produce no record for it.
3. For each remaining item, evaluate all rules in order. Expressions can read `source` and `item`. The selector in
   `fromItem` reads from the item. The selector in `from` still reads from the source record.
4. Each item produces one new canonical record. The records appear in selection order.

A program MUST NOT have nested `forEach`. Version `v0.1.0` of the source mapping language defines no variable for the
position of an item.

## Evaluation semantics

### Evaluation of a source mapping

An execution engine evaluates a source mapping for one source record in these steps:

1. Evaluate the condition program when the descriptor defines one. When the result is `false`, stop. The source mapping
   produces no records.
2. Evaluate each transformation program of the descriptor independently against the same source record.
3. Return the records of all transformation programs. The records of the first transformation program in descriptor
   order come first. Within one transformation program, the records keep the order that the program defines.

Transformation programs do not share state. They cannot read the output of another transformation program.

The evaluation of a source mapping is all-or-nothing. When the condition program or any transformation program fails,
the evaluation of the source mapping fails with one diagnostic and produces no records, even when other transformation
programs succeeded. A source mapping can produce records that refer to each other, for example an entity and its edges.
A partial result could leave edges without their entities.

The first failure in evaluation order determines the diagnostic. The evaluation order is the condition program first,
then the transformation programs in descriptor order. An execution engine MAY evaluate transformation programs in
parallel or in a different order. The result and the diagnostic MUST be the same as for the sequential evaluation in
descriptor order.

### Evaluation of a transformation program

The evaluation of a transformation program is all-or-nothing. When any step fails, the evaluation of the program fails
with one diagnostic and produces no records. The first failure in evaluation order determines the diagnostic. The
evaluation order is deterministic: rules run in program order, and items run in selection order.

For each canonical record, the engine starts with an empty JSON object, evaluates the rules in order, and returns the
resulting object. The result is an object even when all rules are skipped.

#### Evaluation of a rule

For each rule of a transformation program, the engine performs these steps in order:

1. Condition: When the rule has a `when` condition, evaluate it. The result MUST be a boolean, otherwise the evaluation
   fails with a corresponding diagnostic. When the result is `false`, skip the rule. A skipped rule neither changes the
   record nor produces lineage information.
2. Value: Determine the value according to the value source:
   - `value`: the literal.
   - `from` or `fromItem`: the result of the selector. See [Handling of selector results](#handling-of-selector-results).
   - `cel`: the result of the expression, converted to JSON.
3. Missing value: When the selector selected nothing, the rule continues with a default, fails, or is skipped.
4. Transform: When the rule has a `transform` member, apply its transformation step. When the rule has a `transformChain`
   member, apply its transformation steps in order. Each step of a chain receives the value that the previous step
   returned.
5. Assignment: Copy the value and assign it to the target. See [Target construction](#target-construction).
6. Lineage: Determine lineage information. See [Lineage](#lineage).

#### Handling of selector results

A _selector_ selects a list of zero or more values. The `collect`, `default`, and `required` members and the `onMissing`
member of the program define what the rule does with this list.

| Rule has `collect` | Selected values | Result |
| --- | --- | --- |
| No | Exactly one | The value. A selected `null` is the value `null`. |
| No | More than one | Error of category `cardinality` |
| No | None | The value is missing. See below. |
| Yes | Any number | An array of the selected values in selection order. The array is empty when nothing is selected. |

For example, the following rule collects the `name` property of every object in the `interfaces` array into one array:

```json
{"target": "/interfaceNames", "from": "$.interfaces[*].name", "collect": true}
```

For the source record `{"interfaces": [{"name": "eth0"}, {"name": "eth1"}]}`, the rule assigns `["eth0", "eth1"]`. For
the source record `{"interfaces": []}`, the rule assigns `[]`. Without `collect`, the first source record fails with a
`cardinality` error, because the selector selects two values. The second source record is then a missing value.

A rule with a missing value behaves as follows:

1. When the rule has a `default` modifier, the default is the value. The default replaces the missing value only. It
   never replaces a selected `null`, `false`, `0`, an empty string, an empty array, or an empty object.
2. Otherwise, when the rule has a `required: true` modifier, the evaluation fails with a corresponding diagnostic.
3. Otherwise, when the rule has a `required: false` modifier, the execution engine skips the rule.
4. Otherwise, the `onMissing` member of the program decides. The value `error` fails the evaluation with a corresponding
   diagnostic. The value `skip` skips the rule. A skipped rule neither changes the record nor produces lineage
   information.

The `required` modifier overrides the `onMissing` behavior for one rule. A rule with `"required": false` in a program
with `"onMissing": "error"` is optional.

When the execution engine applies a transformation step to a default value, the default is the input of the step. A
transformation step never receives a missing value.

#### Target construction

The `target` member is an [RFC 6901](https://www.rfc-editor.org/info/rfc6901) JSON Pointer. The pointer MUST NOT be the
empty string, because a rule cannot replace the whole record. The pointer MUST start with `/` and MUST escape
`~` as `~0` and `/` as `~1`.

Every reference token of the pointer MUST be non-empty. RFC 6901 allows an empty token, which names a member with the
empty name. This language does not. The pointers `/`, `/a/`, `//a`, and `/a//b` are invalid. A target is a literal in
the program text, so an empty token is a typing error, for example a trailing slash. An execution engine MUST fail
compilation of a rule with such a target and report a corresponding diagnostic.

An execution engine constructs the canonical record through the targets of the rules. The canonical record starts as an
empty object. The root of the record is always an object, so the first token of a pointer is always a member name. To
assign a value at a target, the engine walks the reference tokens of the pointer from the first to the last token:

- When the location that a token names does not exist and more tokens follow, the engine creates it. The new container
  is an array when the next token is a canonical array index. Otherwise, it is an object. A canonical array index is `0`
  or a decimal number without a leading zero and without a sign.
- When the current container is an object, the token is a member name.
- When the current container is an array, the token MUST be a canonical array index that is less than or equal to the
  length of the array. The index equal to the length appends an element. A smaller index replaces or descends into an
  existing element. A larger index would leave a gap, which is an error.
- The last token receives the value. An existing value at the target is replaced.
- The token `-` has no special meaning. [RFC 6901](https://www.rfc-editor.org/info/rfc6901) uses it for the nonexistent
  element after the last element of an array, and JSON Patch uses it to append an element. This source mapping language
  does not use it for appending. To append, use the index that equals the length of the array. The token `-` will become
  a member name in an object and lead to an error if used in an array.

An execution engine MUST fail the following evaluations with a corresponding diagnostic:

- The pointer continues below a location that holds a string, a number, a boolean, or `null`. Only an object or an array
  can contain further locations. The engine MUST NOT replace the existing value with a container. For example, the
  target `/name/first` fails when an earlier rule assigned the string `"db-01"` to `/name`.
- An array token is not a canonical index, or it is larger than the length of the array.

A rule can replace an existing value only at the last token of its pointer. A rule with the target `/name` replaces the
string `"db-01"`. A rule with the target `/name/first` fails.

A later rule can replace a value that an earlier rule assigned. A later rule can also assign beneath an object or array
that an earlier rule assigned. The rule order defines the result.

The following rules show the construction. Each row applies to the record that the previous rows built. The ellipsis
`...` stands for the members that earlier rows created:

| Rule | Record after the rule |
| --- | --- |
| `{"target": "/identifiers", "value": [{"type": "serial-number"}]}` | `{"identifiers": [{"type": "serial-number"}]}` |
| `{"target": "/identifiers/0/value", "value": "SN-42"}` | `{"identifiers": [{"type": "serial-number", "value": "SN-42"}]}` |
| `{"target": "/tags/0", "value": "prod"}` | `{..., "tags": ["prod"]}` |
| `{"target": "/a~1b/~0key", "value": 1}` | `{..., "a/b": {"~key": 1}}` |

To create an object with member names that look like array indexes, assign an empty object first. For example, a rule
with `"target": "/ports", "value": {}` lets a later rule use `/ports/80`. Without it, the engine creates an array for
`ports`, and the index `80` is larger than the array length.

## Selectors

A _selector_ is an [RFC 9535](https://www.rfc-editor.org/info/rfc9535) JSONPath query. The source mapping language
accepts a restricted subset of RFC 9535 and keeps its semantics. An execution engine MUST fail compilation of a selector
that uses any other syntax with a corresponding diagnostic.

### Accepted syntax

A selector starts with the root identifier `$`. It is followed by zero or more segments. A segment is one of the
following forms. Each form uses the production of [RFC 9535](https://www.rfc-editor.org/info/rfc9535) that the table
names.

| Form | Example | RFC 9535 production |
| --- | --- | --- |
| Dot name | `.serial_no` | [`member-name-shorthand`](https://www.rfc-editor.org/info/rfc9535/#section-2.5.1.1) |
| Quoted name | `['device-type']`, `["device-type"]` | [`name-selector`](https://www.rfc-editor.org/info/rfc9535/#name-collected-abnf-grammars) in a bracketed segment |
| Index | `[0]`, `[12]` | [`index-selector`](https://www.rfc-editor.org/info/rfc9535/#name-syntax-5) with a non-negative integer |
| Wildcard | `[*]`, `.*` | [`wildcard-selector`](https://www.rfc-editor.org/info/rfc9535/#name-collected-abnf-grammars) |

A selector MUST NOT contain whitespace outside of a quoted name. RFC 9535 allows whitespace between segments, for example
`$ .a`, and inside the brackets of a segment, for example `$[ 0 ]` and `$[ 'a' ]`. It does not allow whitespace before
`$` or after the last segment. This language allows whitespace in none of these positions, so each selector has exactly
one text form. The selector `$.a` is valid, and `$ .a`, `$[ 0 ]`, and `$[ 'a' ]` are not. An engine MUST fail compilation
of a selector with whitespace outside of a quoted name.

A space inside a quoted name is part of the name, for example `$['device type']`. A tab, a line feed, and a carriage
return are control characters. RFC 9535 does not allow them unescaped in a quoted name, so a selector writes them as
`\t`, `\n`, and `\r`.

A bracketed segment contains exactly one selector. The language rejects:

- Descendant segments (`..`)
- Slices (`[1:3]`)
- Filters (`[?@.a == 1]`)
- Negative indexes (`[-1]`)
- Selector lists (`['a','b']`)
- Function extensions (`length(@.a)`)

The restriction keeps the work of a selector bounded. It also lets tools derive precise lineage for every selected value.

A selector that contains no wildcard is a _singular selector_. It selects at most one value. A selector with a wildcard
can select many values.

### Semantics

A selector evaluates against a JSON value. For `from`, `forEach.from`, and the other `from` members, this value is the
source record. For `fromItem`, it is the current item. The root identifier `$` always refers to the value that the
selector evaluates against.

The selection follows [RFC 9535, section 2](https://www.rfc-editor.org/info/rfc9535). It adds the following rules:

- A name selector selects the member with this name only when the value is an object and has the member. It selects
  nothing otherwise.
- An index selector selects the element only when the value is an array and has this index. It selects nothing otherwise.
- A wildcard selects all elements of an array in index order. It selects all members of an object in ascending order of
  their names. RFC 9535 leaves the order of object members unspecified. The source mapping language defines the order so
  that arrays that a rule collects have a deterministic order. See [Order of object members](#order-of-object-members).
- A selected `null` is a value. A selector that finds no member, no element, or no match selects nothing.
- A selector never fails at evaluation time. A selector that does not apply to the type of a value selects nothing.

The selected values form the list of inputs that [Handling of selector results](#handling-of-selector-results) describes.

### Order of object members

A wildcard orders the members of an object by comparing their names as sequences of Unicode scalar values. The execution
engine compares the names from left to right. The first scalar value that differs decides. When one name is a prefix of
another, the shorter name comes first. This order is the same as the order of the UTF-8 encoding of the names, and it is
the order that the `<` operator uses for strings in expressions. The comparison uses no locale, no Unicode
normalization, and no case folding.

This order is not the order of UTF-16 code units that [RFC 8785](https://www.rfc-editor.org/info/rfc8785) uses to sort
property names. The two orders differ when a name contains a character above U+FFFF. For example, U+FF5E is before
U+1F600 in this language, because `0xFF5E < 0x1F600`. In UTF-16 code unit order, U+1F600 is before U+FF5E, because its
first code unit `0xD83D` is less than `0xFF5E`.

The source mapping language chooses scalar value order because its data model defines a string as a sequence of Unicode
scalar values. This order also agrees with the order of strings in CEL. An execution engine whose strings use UTF-16
code units, for example an engine written in Java or JavaScript, MUST NOT use the built-in comparison of its string type
for this order.

## Expressions

The source mapping language uses the [Common Expression Language (CEL)](https://cel.dev/) for conditions and for computed
values. An expression is the string value in `cel`, `when`, or `forEach.when` members of a transformation program, or
the content of a condition program.

The semantics of every accepted CEL construct are those of the
[CEL language definition](https://github.com/cel-expr/cel-spec/blob/v0.27.0/doc/langdef.md) and its standard
definitions in [CEL specification release v0.27.0](https://github.com/cel-expr/cel-spec/releases/tag/v0.27.0). A later
release of CEL does not change this language. A new language version MUST adopt such a release explicitly. The
exceptions are the functions that [String functions](#string-functions) defines. The CEL language definition does not
define them, and the restricted `string(x)` function follows the rules of that section.

The source mapping language restricts CEL to a safe subset. Every expression MUST satisfy the rules of this section, the
rules of this section take precedence over the CEL language definition. This section restricts the accepted syntax,
and it defines how JSON values map to CEL values. The source mapping language does not use the JSON mapping of the CEL
language definition.

### Environment

An expression sees only the variables defined in the [Evaluation context](#evaluation-context). Both variables have the
CEL type [`dyn`](https://github.com/cel-expr/cel-spec/blob/v0.27.0/doc/langdef.md#gradual-type-checking), because JSON
structure is not known at compile time. An expression MUST NOT reference any other identifier. CEL has no access to the
clock, random numbers, the network, files, or the environment. The source mapping language adds none.

### Accepted constructs

The source mapping language accepts the following CEL constructs. It rejects everything else.

| Construct | Accepted forms |
| --- | --- |
| Literals | `null`, booleans, signed integers, doubles, strings, list literals `[a, b]`, and map literals `{'k': v}` |
| Variables | `source`, and `item` in a program with `forEach` |
| Member access | `a.b`, `a['b']`, and `a[0]` |
| Presence test | `has(a.b)`. It is the only macro. It tests whether an object has the member. It returns `true` for a member with the value `null`. |
| Arithmetic | `+`, `-`, `*`, `/`, `%`, and unary `-`. The operator `+` also concatenates strings and lists. |
| Comparison | `==`, `!=`, `<`, `<=`, `>`, `>=` |
| Logic | `&&`, `\|\|`, `!` |
| Conditional | `condition ? a : b` |
| Membership | `x in list`, `key in map` |
| Conversions | `int(x)`, `double(x)`, for numbers and strings as CEL defines them |
| Size | `size(x)` for strings, lists, and maps |
| String predicates | `s.startsWith(t)`, `s.endsWith(t)`, `s.contains(t)`, and `s.matches('regex')`. The argument of `matches` MUST be a string literal. |
| String functions | `string(x)`, `s.lowerAscii()`, `s.upperAscii()`, `s.trim()`, `s.replace(old, new)`, `s.split(sep)`. See [String functions](#string-functions). |

The following constructs are not accepted:

- The macros `all`, `exists`, `exists_one`, `filter`, and `map`. They are the only way to iterate in CEL. The source
  mapping language handles arrays with `collect` and `forEach`.
- Literals of the types `uint` and `bytes`, and the functions that create other CEL types, such as `timestamp`,
  `duration`, `bytes`, `uint`, `bool`, `type`, and `dyn`. The function `string` is accepted only as
  [String functions](#string-functions) defines.
- Extension libraries of CEL and optional syntax, such as `?.` and `optional.of`. The functions listed in the table
  above are the only accepted functions of CEL extension libraries.
- Any function that an execution profile does not declare as a CEL function.

An execution engine MUST decide acceptance on the parsed syntax tree of the expression and not on its text. An engine
MUST NOT detect forbidden constructs with text search. A function that is not in the preceding table, and that the
execution profile does not declare, MUST fail compilation.

The string predicate `s.matches('regex')` returns `true` when the string `s` contains a match for the regular expression
`regex`. The match is not anchored. To match the complete string, start the regular expression with `^` and end it with
`$`, for example `source.site.matches('^BER-[0-9]+$')`. The regular expressions use the syntax of the
[RE2](https://github.com/google/re2/wiki/Syntax) library, as the CEL specification defines.

The argument of `matches` MUST be a single string literal in the program text. A variable, a member access, a function
call, or a concatenation of literals is not a string literal, even when its value is constant. The expression
`source.x.matches(source.pattern)` is invalid. An execution engine MUST decide this on the parsed syntax tree. It MUST
reject an expression that violates this rule with a corresponding diagnostic. It MUST also reject a literal that is not
a valid RE2 regular expression at compilation. A regular expression therefore never depends on source data. This keeps
the cost of compiling and matching it under the control of the program author.

#### String functions

The language accepts a small set of functions to build and normalize strings. The CEL language definition defines
`string(x)` only for the CEL types of the pinned release. The other functions are not part of it. This specification
defines all of them in the following table. An engine MUST NOT apply other behavior, for example from a CEL extension
library.

Every argument and every receiver MUST have the type that the table shows. Any other type raises a CEL error. This
includes `null`. Strings are sequences of Unicode scalar values.

| Function | Arguments | Result |
| --- | --- | --- |
| `string(x)` | `x` is an `int`, a `bool`, or a `string` | For an `int`, its base 10 representation. A negative number starts with `-`. The result has no `+` sign and no leading zero. For a `bool`, `"true"` or `"false"`. For a `string`, the same string. |
| `s.lowerAscii()` | none | A copy of `s`. The letters `A` to `Z` become `a` to `z`. All other characters stay the same. |
| `s.upperAscii()` | none | A copy of `s`. The letters `a` to `z` become `A` to `Z`. All other characters stay the same. |
| `s.trim()` | none | A copy of `s` without the leading and trailing characters that have the Unicode `White_Space` property. This set is broader than [whitespace](#terms). The zero-width space `U+200B` does not have the property. |
| `s.replace(old, new)` | `old` and `new` are strings. | A copy of `s` where each non-overlapping occurrence of `old` is replaced with `new`. The search runs from left to right. `new` can be empty. An empty `old` matches before the first scalar value, between each pair of scalar values, and after the last scalar value. For example, `'abc'.replace('', '-')` is `"-a-b-c-"`, and `''.replace('', '-')` is `"-"`. |
| `s.split(sep)` | `sep` is a string. | A list of the substrings of `s` between the occurrences of `sep`, in order. Adjacent separators produce empty strings. A string without `sep` produces a list with one element, the string itself. An empty `sep` produces a list with one string for each scalar value of `s`, in order. For example, `'abc'.split('')` is `["a", "b", "c"]`, and `''.split('')` is the empty list. |

The case functions are ASCII-only on purpose. They do not depend on a locale or on Unicode case mapping, so every engine
returns the same result.

The function `string(x)` rejects a `double`. The CEL language definition does not define the text of a converted
`double`, and a JSON number becomes an `int` or a `double` depending on how the source system writes it. To build a
string from a number, convert it to an `int` first. For example, `'device-' + string(int(source.id))` gives
`device-123` for the source values `123` and `123.0`. The expression `int(x)` truncates a `double` toward zero, so `123.9`
gives `123`. It fails for a value outside the 64-bit range and for a string that is not an integer, as CEL defines.

### JSON values in expressions

The variables `source` and `item` hold JSON values. The source mapping language maps them to CEL values when an
expression reads them:

| JSON value | CEL value |
| --- | --- |
| Object | A `map` with string keys. Each member value is mapped recursively. |
| Array | A `list`. Each element is mapped recursively. |
| String | A `string` |
| `true`, `false` | A `bool` |
| `null` | The value `null` |
| Number | An `int` or a `double`. See [Numbers in expressions](#numbers-in-expressions). |

A member with the value `null` is present. The expression `has(source.a)` returns `true` for `{"a": null}`. A member
that is absent from the object is not present, and reading it raises a CEL error.

### Numbers in expressions

CEL has the numeric types `int` (signed 64-bit integer) and `double` (IEEE 754 binary64). The source mapping language
converts a JSON number when an expression reads it:

- A number token without a fraction and without an exponent becomes an `int`. A token outside the range of a signed
  64-bit integer cannot be converted.
- Any other token becomes a `double`. A token whose value is too large for a `double` cannot be converted.

An execution engine MUST fail evaluation of an expression if a number cannot be converted with a corresponding
diagnostic. The conversion happens when the expression reads the number or returns the map or list that contains it.
A number that no expression reads never fails this conversion check.

CEL does not convert between `int` and `double` implicitly in arithmetic. For example, `source.temperature_f - 32.0` fails
when `temperature_f` is an `int`. Use `double(source.temperature_f) - 32.0` instead.

Comparisons follow the CEL type checker. The type checker knows the type of a literal, but `source` and `item` values
have the type `dyn`. The rules therefore depend on the static types of the operands:

- Ordering with `<`, `<=`, `>`, and `>=` compares an `int` and a `double` by their mathematical value. The expressions
  `1 < 1.5` and `1.0 >= 1` are both `true`.
- Equality with `==` and `!=` and membership with `in` compare an `int` and a `double` by their mathematical value at
  evaluation. This applies when at least one operand has the type `dyn`. For example, `source.count == 1.0` and
  `source.count in [1.0, 2.0]` are both `true` when `count` is `1`.
- Equality and membership fail at compilation when the static types differ. This applies to `1 == 1.0`,
  `1 in [1.0, 2.0]`, `[1] == [1.0]`, and `{'k': 1} == {'k': 1.0}`. To compare such literals, convert one operand,
  for example `double(1) == 1.0`.

These comparisons convert no value. A comparison of a source value does not depend on whether a source system writes
`1` or `1.0`.

Arithmetic with `int` and `double` uses the semantics of CEL. This means binary floating-point arithmetic for `double`.
The source mapping language does not provide exact decimal arithmetic or arithmetic beyond 64 bits. A source mapping
that needs exact decimal values can copy the value with `from`, which keeps the exact number. It can also use a
built-in transformation function provided by the execution engine.

### Results of expressions

An expression in the `cel` member of a rule produces a CEL value. The execution engine converts the value to JSON:

| CEL value | JSON value |
| --- | --- |
| `bool` | `true` or `false` |
| `int` | A number without a fraction |
| `double` | A number. The value MUST be finite. The execution engine writes the shortest decimal that identifies the same `double`, following [RFC 8785, section 3.2.2.3](https://www.rfc-editor.org/info/rfc8785). A `double` with an integral value is written without a fraction, and negative zero is written as `0`. |
| `string` | A string |
| `null` | `null` |
| `list` | An array. The execution engine converts each element. |
| `map` | An object. Every key MUST be a string. The execution engine converts each value. |

An execution engine MUST fail the evaluation of an expression with a corresponding diagnostic if it produces any other
result. This includes `NaN`, infinities, and maps with non-string keys.

An execution engine MUST fail the evaluation of an expression with a corresponding diagnostic if the following failures
occur:

- An expression that raises a CEL error, for example because of a missing member, a type mismatch, an integer overflow,
  or a division of integers by zero. The exceptions are the errors that CEL ignores. See
  [Errors in logical operators](#errors-in-logical-operators).
- A `when` expression or a condition program returns a value that is not a boolean.
- An expression result is not a JSON value.

When several sub-expressions raise a CEL error, CEL does not define which error the evaluation reports. The diagnostic
of such a failure MAY identify any of these errors.

An expression that reads a missing member fails. To handle missing members, test them with `has(...)` in a condition, or
use a selector with `default`, `required`, or `onMissing` modifiers. The `has` macro tests only the last member of its
operand. The earlier members MUST exist. The expression `has(source.a.b)` fails when `a` is missing. Write
`has(source.a) && has(source.a.b)` to test both. This works because `has(source.a)` is `false` when `a` is missing, and
the error in the other operand is then ignored (see the next section for an explanation why).

#### Errors in logical operators

The operators `&&` and `||` follow the CEL definition and do not evaluate strictly from left to right. When one operand
determines the result, the other operand MAY or MAY NOT be evaluated, and an error in it is ignored. An operand
determines the result when it is `false` for `&&` and `true` for `||`. Both operators are commutative with respect to
errors. For example, `source.a.b == 1 && false` evaluates to `false` even when `source.a` is missing, and
`true || source.a.b == 1` evaluates to `true`.

An engine MUST NOT define a different behavior, for example by always evaluating the left operand first and failing on
its error. An engine MUST evaluate the conditional `c ? a : b` strictly. It evaluates `c`, and then only the selected
branch. An error in the other branch is never raised.

To get left-to-right evaluation, use the conditional: write `c ? e : false` for `c && e`, and `c ? true : e` for
`c || e`. A program can rely on this order to guard a member access, for example
`has(source.a) ? source.a.b == 1 : false`.

## Transformation steps

A _transformation step_ converts the value of a rule. A transformation step calls a function provided by the execution
engine. The source mapping language defines how a program calls a function. It does not define what functions are or
should be made available by an execution engine. The execution profile selected in a source mapping descriptor defines
what functions are available to a transformation program at evaluation time.

### Syntax

A transformation step is a JSON object with these members:

| Member | JSON type | Required | Description |
| --- | --- | --- | --- |
| `name` | string | Yes | The name of the function |
| `args` | object | No | The named arguments of the function. The default is an empty object. |

A rule can contain one transformation step in the `transform` member. A rule can contain an ordered list of
transformation steps in the `transformChain` member. The `transformChain` member is a non-empty array of transformation
steps. The steps apply in order from the first to the last element. A rule MUST NOT contain both members.

```json
{"target": "/observedAt", "from": "$.observed_at", "transform": {"name": "rfc3339-utc"}}
```

```json
{
  "target": "/temperature/value",
  "from": "$.asset.temperature_f",
  "transform": {
    "name": "convert_unit",
    "args": {"sourceUnit": "[degF]", "targetUnit": "Cel"}
  }
}
```

In the example above, the `args` object of this step has two named arguments: `sourceUnit` and `targetUnit`. The values
are codes of the [Unified Code for Units of Measure (UCUM)](https://ucum.org/ucum). The code `[degF]` stands for degrees
Fahrenheit. The code `Cel` stands for degrees Celsius. The example function converts the Fahrenheit value from the
source record to Celsius.

The following rule applies two steps with `transformChain`. The first step has arguments and the second step has none. The
second step receives the result of the first step:

```json
{
  "target": "/temperature/value",
  "from": "$.asset.temperature_f",
  "transformChain": [
    {"name": "convert_unit", "args": {"sourceUnit": "[degF]", "targetUnit": "Cel"}},
    {"name": "roundToInteger"}
  ]
}
```

The functions `rfc3339-utc`, `convert_unit`, and `roundToInteger` are illustrative. This specification document does
not define them. The names and the meaning of the arguments are defined by the execution engine. The source mapping
language checks only that `args` is a JSON object.

A function name MUST match the regular expression `[a-z][a-zA-Z0-9]*([-_][a-zA-Z0-9]+)*`. It starts with a lowercase
letter and can contain letters of both cases, digits, hyphens, and underscores. A hyphen or an underscore MUST be
followed by a letter or a digit, so a name cannot end with a separator or contain two separators in a row. Function
names are case-sensitive, so `roundToInteger` and `roundtointeger` are different names.

The values in `args` are static JSON values. They are never selectors or expressions. A step cannot read other source
values. When a conversion needs several source values, use an expression.

### Contract for functions

An execution profile defines every built-in function supported by an execution engine that a program can call.
A function of an execution engine MUST satisfy these requirements:

- The function is pure. Its result depends only on its input value and its arguments.
- The function has no access to the clock, random numbers, the network, files, the environment, the locale, the time
  zone, or mutable state.
- The input and the output are JSON values.
- The definition states which JSON types the function accepts, which arguments it takes, and the JSON type of its result.
- The function fails when the input has a type that the function does not accept. This includes `null`, unless the
  definition states that the function accepts `null`.
- The function fails when the input has an accepted type but an invalid value.
- The function result has one canonical form for equal inputs.

An execution engine MUST validate each step before evaluation. A step fails compilation when the function does not exist
in the execution profile, or when the arguments do not satisfy the definition of the function.

## Lineage

The source mapping language makes the relation between source values and target values explicit. A conforming engine
MUST be able to report one _lineage entry_ for each rule that assigned a value. A lineage entry SHOULD provide the
following information:

| Field | Meaning |
| --- | --- |
| `target` | The JSON Pointer of the target of the rule |
| `origin` | `literal` for `value`, `selector` for `from` and `fromItem`, `expression` for `cel`, and `default` when the rule used `default` |
| `sources` | JSON Pointers into the source record of all values that contributed to the target value |
| `dynamic` | `true` when the value depends on source values that cannot be named with a JSON Pointer |
| `functions` | The names of the transform steps in application order |

The sources of a rule can be determined as follows:

- For a `literal` or a `default` origin, `sources` is empty.
- For a `selector` origin, `sources` contains the location of each selected value. A selector in `fromItem` reports the
  location in the source record, not relative to the item. The location is the item location followed by the selected
  path. For a `collect` modifier in a rule, the lineage entry contains the location of every collected value.
- For an `expression` origin, `sources` contains the pointer of every maximal access chain that starts at `source` or
  `item` and consists of constant member names and constant indexes. For example, `source.asset.serial_no` and
  `source['asset']['serial_no']` both give `/asset/serial_no`. An access chain ends at the first element that is not a
  constant. An expression that uses `source` without access, for example `size(source)`, contributes the pointer `""`.
  An expression with an access chain that ends at a non-constant index, for example `source.items[source.position]`,
  contributes the pointer of the part that is constant and sets `dynamic` to `true`.

An execution engine SHOULD also report the source locations that the `when` expressions, the `forEach` selector, and the
condition program read. They decide whether a target value exists.

Because every target and selector is a literal, a tool can derive the same information without a source record. It can
list the selector or the access chain of every rule and the target that the rule assigns. Only `dynamic` accesses depend
on the data.

## Diagnostics

An execution engine MUST be able to produce a _diagnostic_ with a failure category and a location for every failure case
listed in this language specification. The source mapping language does not define what failure categories should be
available and how errors should be modeled, this is up to each execution engine implementation and the constraints
imposed by the broader framework implementation.

A diagnostic MUST NOT contain the complete source record or the complete program. An execution engine SHOULD NOT include
source values in the message.

## Compatibility and evolution

The source mapping language evolves with the version rules in [Language version](#language-version). These additions are
compatible and can appear in a `MINOR` version:

- New optional members of a program, a rule, or `forEach`
- New CEL functions in the accepted constructs
- New values for members that accept a closed set of values, such as `onMissing`

These changes are breaking and require a `MAJOR` version:

- A change of the evaluation order or the handling of missing values and `null`
- A change of the result of an existing construct
- The removal of a member or a construct

The following areas are intentionally open for later versions:

- Nested iteration and a variable for the position of an item
- Selectors with filters
- Exact decimal arithmetic in expressions
- Handling of a failed conversion other than failing the evaluation, for example the use of a default value

## Appendix A: Complete example

This appendix provides a full example for a transformation program that is applied to a source record to create
a canonical record of the _Operational Context Graph_.

The source record:

```json
{
  "asset": {
    "serial_no": "SN-42",
    "hostname": "db-01",
    "temperature_f": 86
  },
  "observed_at": "2026-09-23T08:15:00Z",
  "labels": {
    "site": "BER-1"
  }
}
```

The condition program `example-cmdb-device-condition.cel`:

```cel
has(source.asset.serial_no) && source.asset.serial_no != ''
```

The transformation program `example-cmdb-device-transformation.json`:

```json
{
  "$schema": "https://operational-context-graph.dev/schemas/source-mapping-language-0.1.0.json",
  "version": "0.1.0",
  "onMissing": "error",
  "rules": [
    {"target": "/entityType", "value": "device"},
    {"target": "/identifiers", "value": [{"type": "serial-number"}]},
    {"target": "/identifiers/0/value", "from": "$.asset.serial_no", "required": true},
    {"target": "/name", "from": "$.asset.hostname", "required": true},
    {"target": "/temperature/value", "cel": "(double(source.asset.temperature_f) - 32.0) * 5.0 / 9.0"},
    {"target": "/temperature/unit", "value": "Cel"},
    {"target": "/observedAt", "from": "$.observed_at", "transform": {"name": "rfc3339-utc"}},
    {"target": "/source/system", "value": "example-cmdb"},
    {"target": "/additionalProperties", "from": "$.labels"}
  ]
}
```

The condition evaluates to `true`. The transformation program produces this canonical record, assuming that the
execution profile defines `rfc3339-utc` function as the normalization of an RFC 3339 timestamp to UTC:

```json
{
  "entityType": "device",
  "identifiers": [
    {
      "type": "serial-number",
      "value": "SN-42"
    }
  ],
  "name": "db-01",
  "temperature": {
    "value": 30,
    "unit": "Cel"
  },
  "observedAt": "2026-09-23T08:15:00Z",
  "source": {
    "system": "example-cmdb"
  },
  "additionalProperties": {
    "site": "BER-1"
  }
}
```

An execution engine could report this lineage for the rules with a source:

| Target | Origin | Sources | Dynamic | Functions |
| --- | --- | --- | --- | --- |
| `/identifiers/0/value` | `selector` | `/asset/serial_no` | `false` | none |
| `/name` | `selector` | `/asset/hostname` | `false` | none |
| `/temperature/value` | `expression` | `/asset/temperature_f` | `false` | none |
| `/observedAt` | `selector` | `/observed_at` | `false` | `rfc3339-utc` |
| `/additionalProperties` | `selector` | `/labels` | `false` | none |

The following program uses `forEach` to produce one edge for each enabled network interface. With the source record

```json
{
  "asset": {"serial_no": "SN-42"},
  "interfaces": [
    {"name": "eth0", "enabled": true, "speed_mbps": 10000},
    {"name": "mgmt0", "enabled": false},
    {"name": "eth1", "enabled": true}
  ]
}
```

and the example program from [Iteration with `forEach`](#iteration-with-foreach) section

```json
{
  "version": "0.1.0",
  "forEach": {
    "from": "$.interfaces[*]",
    "when": "has(item.enabled) && item.enabled"
  },
  "rules": [
    {"target": "/edgeType", "value": "has-interface"},
    {"target": "/from/serialNumber", "from": "$.asset.serial_no"},
    {"target": "/to/name", "fromItem": "$.name"},
    {"target": "/to/speedMbps", "fromItem": "$.speed_mbps", "required": false}
  ]
}
```

the result is a list of two records in this order:

```json
[
  {
    "edgeType": "has-interface",
    "from": {"serialNumber": "SN-42"},
    "to": {"name": "eth0", "speedMbps": 10000}
  },
  {
    "edgeType": "has-interface",
    "from": {"serialNumber": "SN-42"},
    "to": {"name": "eth1"}
  }
]
```

The item `mgmt0` is skipped because `forEach.when` is `false`. The item `eth1` has no `speed_mbps`. The rule for
`/to/speedMbps` has `"required": false`, so the execution engine skips it, even though the program uses the default
`onMissing: error`.

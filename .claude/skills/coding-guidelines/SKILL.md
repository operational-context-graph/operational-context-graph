---
name: coding-guidelines
description: >
  General coding guidelines for the project. This skill provides style guides, common practices and
  patterns, and a pre-defined set of to be used libraries and frameworks for all programming languages
  used in the project.
---

# Coding Guidelines

General coding guidelines for all programming languages used in the project.

## Go Development

All Go code MUST follow the [Google Go Style Guide](https://google.github.io/styleguide/go/guide).

All Go code MUST follow the [Google Go Style Best Practices](https://google.github.io/styleguide/go/best-practices) on
how to best apply the Go Style Guide.

### Documentation

All Go code MUST be documented. Code documentation MUST adhere to the [Go doc comments](https://go.dev/doc/comment)
guide and follow the conventions defined in the [Google Go Style Documentation Best Practices](https://google.github.io/styleguide/go/best-practices#documentation).

- All packages must have a package comment introducing the package. Public, non-internal packages should have a package
  comment explaining the purpose of the package and give a brief overview of the most important parts of its API.
- All named structs (not only exported ones) must have a doc comment explaining their purpose in the package and overall
  application context.
- All functions and methods (not only exported ones) must have a doc comment explaining what they do and return.
  A doc comment for a function should not narrate the implementation, but capture key conceptual aspects of what
  the function does.
- The implementation of each function and method should contain phase-oriented comments explaining the intent of each
  step/phase and the response behavior of the function or method. Here a step/phase is a specific code block in the
  function or method implementation, and the comment explains the intent of the code block.
- Each test case must contain a doc comment explaining purpose and scope of the test case, and what broader rules and
  constraints of the application's business logic it tests.
- The implementation of each test case should contain inline comments for explaining test setup, performed actions and
  assertions, plus fixture behavior and failure injection.
- Test utilities (structs, functions, and methods) should be documented like any other business logic, i.e., all the
  documentation guidelines stated so far also apply to test utilities.

### Libraries and Tools

All components and services in this project MUST use the following libraries, frameworks, and tools for the defined
purpose:

- The [Gin Web Framework](https://gin-gonic.com/en/docs/) (Go package `github.com/gin-gonic/gin`) for all  HTTP-based
  APIs, especially for all RESTful APIs.
- [koanf](https://github.com/knadh/koanf) (Go package `github.com/knadh/koanf/v2`) for reading configuration files and
  [go-playground/validator](https://github.com/go-playground/validator) (Go package `github.com/go-playground/validator/v10`)
  to perform content validation on the loaded configuration. All services in the project should use the combination of
  these two libraries to define and load application configuration from static configuration files and support overriding
  configuration values through environment variables. Each service must additionally define dependencies for the `koanf`
  providers it intends to use / support (e.g. `github.com/knadh/koanf/providers/file`, `github.com/knadh/koanf/providers/env/v2`),
  etc. The preferred file format for static configuration files is YAML, and the `koanf` YAML parser from the Go package
  `github.com/knadh/koanf/parsers/yaml` should be used to parse YAML configuration files.
- All tests should make use of the assertions and mock functionality provided by the [testify](https://github.com/stretchr/testify)
  testing toolkit (Go package `github.com/stretchr/testify`). The [mockery](https://github.com/vektra/mockery) mock code
  autogenerator (Go package `github.com/vektra/mockery/v3`) can be optionally used per component as a code generator for
  `testify/mock`-compatible mocks. It can be used in components where interfaces are large or change frequently, but
  smaller components that hand-write their mocks do not need to adopt it. Adoption of mock generation MUST be an explicit
  design decision defined by the developer, don't adopt this technique per se in any of the components.
- The [Goose](https://github.com/pressly/goose) database migration tool for evolving database schemas.

One of the following database drivers MUST be used for the respective database technologies:

- [pgx](https://github.com/jackc/pgx) (Go package `github.com/jackc/pgx/v5`) as the driver and toolkit for PostgreSQL.
- [go-mysql-org/go-mysql](https://github.com/go-mysql-org/go-mysql) (Go package `github.com/go-mysql-org/go-mysql/driver`)
  for all databases supporting the MySQL network protocol (e.g. Apache Doris). The library also provides a MySQL client
  package `github.com/go-mysql-org/go-mysql/client` which supports connection pooling and response streaming. Business
  logic requiring such functionality should make use of this client package.

### Tests

Use [Testcontainers for Go](https://golang.testcontainers.org/) to create and clean up container-based dependencies for
automated integration/smoke tests. This includes for example tests requiring a database (see the
[Getting started with Testcontainers for Go](https://testcontainers.com/guides/getting-started-with-testcontainers-for-go/)
guide for an example). Use the [testify suite](https://pkg.go.dev/github.com/stretchr/testify/suite) package to implement
common test setup and teardown actions for the Testcontainers.

## Helm Charts

### Tests

Use the Helm [unittest](https://github.com/helm-unittest/helm-unittest) plugin to define unit tests for each Helm chart.

All tests should be created in a dedicated `tests` directory in the chart. Individual test files should follow the
defined templates, i.e., each template file should be complemented with a test file following the naming schema below.

```text
<chart-directory>
├── Chart.yaml
├── README.md
├── templates
│   ├── some-deployment.yaml
│   ├── some-service.yaml
│   └── ...
├── tests
│   ├── some-deployment_test.yaml
│   ├── some-service_test.yaml
│   └── ...
└── values.yaml
```

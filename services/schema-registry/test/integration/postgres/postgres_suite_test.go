package postgres_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/suite"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

const postgresImage = "postgres:18"

// PostgreSQLSuite provisions a PostgreSQL container and applies all service
// migrations before each database-backed test.
type PostgreSQLSuite struct {
	suite.Suite

	Context     context.Context
	Container   *tcpostgres.PostgresContainer
	Database    *sql.DB
	DatabaseURL string
}

// SetupSuite provisions a disposable PostgreSQL server and a migration-capable connection for database boundary tests.
func (suite *PostgreSQLSuite) SetupSuite() {
	// Start one container for the suite and wait until PostgreSQL finishes its startup sequence.
	suite.Context = context.Background()

	container, err := tcpostgres.Run(
		suite.Context,
		postgresImage,
		tcpostgres.WithDatabase("schema_registry"),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("postgres"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
		),
	)
	suite.Require().NoError(err)
	suite.Container = container

	// Retain the resolved endpoint so individual tests can create their own production pools.
	databaseURL, err := container.ConnectionString(suite.Context, "sslmode=disable")
	suite.Require().NoError(err)
	suite.DatabaseURL = databaseURL

	// Keep an administrative handle for migrations, fixture insertion, and controlled corruption.
	database, err := sql.Open("pgx", databaseURL)
	suite.Require().NoError(err)
	suite.Database = database
	suite.Require().NoError(database.PingContext(suite.Context))
	suite.Require().NoError(goose.SetDialect("postgres"))
}

// SetupTest applies migrations so each test begins with an empty registry schema.
func (suite *PostgreSQLSuite) SetupTest() {
	// Recreate the registry tables before each serial suite method loads its own fixtures.
	suite.Require().NoError(goose.UpContext(suite.Context, suite.Database, migrationDirectory()))
}

// TearDownTest rolls back the registry migration to isolate database fixtures between tests.
func (suite *PostgreSQLSuite) TearDownTest() {
	// Remove the registry tables so subsequent methods cannot inherit fixture state.
	suite.Require().NoError(goose.DownContext(suite.Context, suite.Database, migrationDirectory()))
}

// TearDownSuite closes database handles and terminates the suite-owned container.
func (suite *PostgreSQLSuite) TearDownSuite() {
	// Release the administrative handle before terminating the suite-owned database server.
	if suite.Database != nil {
		suite.Require().NoError(suite.Database.Close())
	}
	if suite.Container != nil {
		suite.Require().NoError(suite.Container.Terminate(suite.Context))
	}
}

// migrationDirectory locates the component's canonical migrations relative to the integration package.
func migrationDirectory() string {
	// Locate the single canonical migration directory relative to this integration package, independent of temporary database paths.
	return filepath.Join("..", "..", "..", "migrations")
}

// runPostgreSQLSuite connects database test suites to testify's setup, isolation, and cleanup lifecycle.
func runPostgreSQLSuite(t *testing.T, testSuite suite.TestingSuite) {
	// Let testify discover test methods and invoke the shared setup and teardown hooks.
	suite.Run(t, testSuite)
}

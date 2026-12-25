package postgres

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	database "github.com/kubeshop/testkube/pkg/database/postgres"
	"github.com/kubeshop/testkube/pkg/database/postgres/migrations"
)

const defaultPostgresTestURL = "postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable"

// templateLockKey is the advisory lock that lets one process at a time build a template.
const templateLockKey int64 = 0x746b746d706c // "tktmpl" in ASCII

// PreparePostgresTestDatabase creates a temporary Postgres database with migrations applied.
func PreparePostgresTestDatabase(t testing.TB, baseName string) (*database.DB, func()) {
	t.Helper()

	ctx := context.Background()
	dsn := os.Getenv("API_POSTGRES_URL")
	if dsn == "" {
		dsn = defaultPostgresTestURL
	}

	// Parse the connection config
	poolCfg, err := pgxpool.ParseConfig(dsn)
	require.NoError(t, err)

	// Connect to the base database to create our test database
	basePool, err := pgxpool.New(ctx, dsn)
	require.NoError(t, err)

	// Generate unique database name
	dbName := generateTestDBName(baseName, t.Name())

	template, err := ensureTemplateDatabase(ctx, poolCfg.ConnConfig, migrations.Fs)
	require.NoError(t, err, "prepare the template database")

	// Create fresh test database
	_, err = basePool.Exec(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s", dbName))
	require.NoError(t, err)
	_, err = basePool.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s TEMPLATE %s", dbName, template))
	require.NoError(t, err)

	// Connect to the new database by modifying the parsed config
	poolCfg.ConnConfig.Database = dbName
	testPool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	require.NoError(t, err)

	testDB := &database.DB{
		Pool: testPool,
	}

	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			testDB.Close()
			if _, err := basePool.Exec(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s", dbName)); err != nil {
				t.Logf("failed to drop database %s: %v", dbName, err)
			}
			basePool.Close()
		})
	}

	t.Cleanup(cleanup)

	return testDB, cleanup
}

// ensureTemplateDatabase returns the name of a database that has the given migrations applied,
// and builds it if the server does not have it.
//
// The name contains a hash of the migrations, so a changed migration never uses an old schema.
// Templates of other migration sets stay on the server, because a test run of another branch
// can use them at the same time.
func ensureTemplateDatabase(ctx context.Context, cfg *pgx.ConnConfig, migrationFiles fs.FS) (string, error) {
	fingerprint, err := migrationsFingerprint(migrationFiles)
	if err != nil {
		return "", err
	}
	name := "testkube_test_template_" + fingerprint

	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return "", err
	}
	// The end of the session also releases the advisory lock.
	defer conn.Close(ctx)

	// The name exists only after a complete build, so this check does not need the lock.
	if exists, err := databaseExists(ctx, conn, name); err != nil || exists {
		return name, err
	}
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", templateLockKey); err != nil {
		return "", err
	}
	// Another process can build the template while this one waits for the lock.
	if exists, err := databaseExists(ctx, conn, name); err != nil || exists {
		return name, err
	}

	// The rename is the last step, so an interrupted build never leaves an incomplete template.
	building := name + "_building"
	if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+building+" WITH (FORCE)"); err != nil {
		return "", err
	}
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+building+" TEMPLATE template0"); err != nil {
		return "", err
	}
	if err := applyMigrations(ctx, cfg, building, migrationFiles); err != nil {
		return "", err
	}
	// Postgres refuses to copy a database that has an open session.
	if _, err := conn.Exec(ctx, "ALTER DATABASE "+building+" WITH ALLOW_CONNECTIONS false"); err != nil {
		return "", err
	}
	if _, err := conn.Exec(ctx, "ALTER DATABASE "+building+" RENAME TO "+name); err != nil {
		return "", err
	}
	return name, nil
}

func databaseExists(ctx context.Context, conn *pgx.Conn, name string) (bool, error) {
	var exists bool
	err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&exists)
	return exists, err
}

func applyMigrations(ctx context.Context, cfg *pgx.ConnConfig, dbName string, migrationFiles fs.FS) (err error) {
	cfg = cfg.Copy()
	cfg.Database = dbName
	db := stdlib.OpenDB(*cfg)
	defer func() { err = errors.Join(err, db.Close()) }()

	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrationFiles)
	if err != nil {
		return err
	}
	_, err = provider.Up(ctx)
	return err
}

// migrationsFingerprint returns a short hash of the names and the contents of the migrations.
func migrationsFingerprint(migrationFiles fs.FS) (string, error) {
	names, err := fs.Glob(migrationFiles, "*.sql")
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, name := range names {
		content, err := fs.ReadFile(migrationFiles, name)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s %d\n", name, len(content))
		h.Write(content)
	}
	return fmt.Sprintf("%x", h.Sum(nil))[:12], nil
}

// generateTestDBName creates a unique, valid Postgres database name.
func generateTestDBName(baseName, testName string) string {
	sanitizedBase := SanitizeIdentifier(baseName)
	const hashLen = 12
	const maxIdentifierLen = 63
	maxBaseLen := maxIdentifierLen - hashLen - 1
	if maxBaseLen < 1 {
		maxBaseLen = 1
	}
	if len(sanitizedBase) > maxBaseLen {
		sanitizedBase = sanitizedBase[:maxBaseLen]
	}
	// The seed is random, because processes that start together can read the same clock value.
	seed := fmt.Sprintf("%s_%s_%s", baseName, testName, rand.Text())
	hash := fmt.Sprintf("%x", sha1.Sum([]byte(seed)))[:hashLen]
	return fmt.Sprintf("%s_%s", sanitizedBase, hash)
}

// SanitizeIdentifier sanitizes a name to be a valid Postgres identifier.
func SanitizeIdentifier(name string) string {
	name = strings.ToLower(name)
	var builder strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
			builder.WriteRune(r)
		case r >= '0' && r <= '9':
			builder.WriteRune(r)
		case r == '_':
			builder.WriteRune(r)
		default:
			builder.WriteRune('_')
		}
	}

	sanitized := builder.String()
	if sanitized == "" {
		sanitized = "testdb"
	}
	if sanitized[0] >= '0' && sanitized[0] <= '9' {
		sanitized = "db_" + sanitized
	}

	return sanitized
}

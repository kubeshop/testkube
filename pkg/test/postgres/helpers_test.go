package postgres

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/pkg/database/postgres/migrations"
	"github.com/kubeshop/testkube/pkg/utils/test"
)

func TestMigrationsFingerprint(t *testing.T) {
	base := fstest.MapFS{"1_a.sql": {Data: []byte("one")}, "2_b.sql": {Data: []byte("two")}}
	want, err := migrationsFingerprint(base)
	require.NoError(t, err)

	tests := []struct {
		name  string
		files fstest.MapFS
		same  bool
	}{
		{name: "same files", files: fstest.MapFS{"2_b.sql": {Data: []byte("two")}, "1_a.sql": {Data: []byte("one")}}, same: true},
		{name: "changed content", files: fstest.MapFS{"1_a.sql": {Data: []byte("one")}, "2_b.sql": {Data: []byte("TWO")}}},
		{name: "changed name", files: fstest.MapFS{"1_a.sql": {Data: []byte("one")}, "3_b.sql": {Data: []byte("two")}}},
		{name: "added file", files: fstest.MapFS{"1_a.sql": {Data: []byte("one")}, "2_b.sql": {Data: []byte("two")}, "3_c.sql": {}}},
		{name: "removed file", files: fstest.MapFS{"1_a.sql": {Data: []byte("one")}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := migrationsFingerprint(tt.files)
			require.NoError(t, err)
			assert.Equal(t, tt.same, got == want)
		})
	}
}

func TestPreparePostgresTestDatabase_Integration(t *testing.T) {
	test.IntegrationTest(t)
	ctx := t.Context()

	first, _ := PreparePostgresTestDatabase(t, "template_copy")
	second, _ := PreparePostgresTestDatabase(t, "template_copy")

	sqlDB := stdlib.OpenDBFromPool(first.Pool)
	t.Cleanup(func() { _ = sqlDB.Close() })
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.Fs)
	require.NoError(t, err)
	pending, err := provider.HasPending(ctx)
	require.NoError(t, err)
	assert.False(t, pending, "the copy must have every migration")

	_, err = first.Pool.Exec(ctx, "CREATE TABLE only_in_first (id int)")
	require.NoError(t, err)
	var visible bool
	require.NoError(t, second.Pool.QueryRow(ctx, "SELECT to_regclass('only_in_first') IS NOT NULL").Scan(&visible))
	assert.False(t, visible, "a change in one test database must not reach another one")
}

func TestEnsureTemplateDatabase_Integration(t *testing.T) {
	test.IntegrationTest(t)

	tests := []struct {
		name string
		// leftover leaves the database of an interrupted build on the server.
		leftover  bool
		migration string
		wantErr   bool
	}{
		{name: "concurrent callers share one build", migration: "CREATE TABLE marker AS SELECT 1 AS id;"},
		{name: "an interrupted build is replaced", leftover: true, migration: "CREATE TABLE marker AS SELECT 1 AS id;"},
		{name: "a failed migration leaves no template", migration: "SELECT * FROM missing_table;", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			cfg, conn := connectTestServer(t)

			// The unique comment gives each run its own template, so the build always starts from nothing.
			files := fstest.MapFS{"1_marker.sql": {Data: fmt.Appendf(nil,
				"-- +goose Up\n-- %s\n%s\n", generateTestDBName("marker", t.Name()), tt.migration)}}
			fingerprint, err := migrationsFingerprint(files)
			require.NoError(t, err)
			template := "testkube_test_template_" + fingerprint
			dropDatabaseOnCleanup(t, conn, template)
			dropDatabaseOnCleanup(t, conn, template+"_building")
			if tt.leftover {
				_, err := conn.Exec(ctx, "CREATE DATABASE "+template+"_building TEMPLATE template0")
				require.NoError(t, err)
			}

			const callers = 5
			names, errs := make([]string, callers), make([]error, callers)
			var wg sync.WaitGroup
			for i := range callers {
				wg.Go(func() { names[i], errs[i] = ensureTemplateDatabase(ctx, cfg, files) })
			}
			wg.Wait()

			exists, err := databaseExists(ctx, conn, template)
			require.NoError(t, err)
			assert.Equal(t, !tt.wantErr, exists)
			for i := range callers {
				if tt.wantErr {
					assert.ErrorContains(t, errs[i], "missing_table")
					continue
				}
				require.NoError(t, errs[i])
				assert.Equal(t, template, names[i])
			}
			if tt.wantErr {
				return
			}

			copied := generateTestDBName("marker_copy", t.Name())
			dropDatabaseOnCleanup(t, conn, copied)
			_, err = conn.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s TEMPLATE %s", copied, template))
			require.NoError(t, err)
			copyCfg := cfg.Copy()
			copyCfg.Database = copied
			copyConn, err := pgx.ConnectConfig(ctx, copyCfg)
			require.NoError(t, err)
			t.Cleanup(func() { _ = copyConn.Close(context.Background()) })
			var rows int
			require.NoError(t, copyConn.QueryRow(ctx, "SELECT count(*) FROM marker").Scan(&rows))
			assert.Equal(t, 1, rows)
		})
	}
}

func connectTestServer(t *testing.T) (*pgx.ConnConfig, *pgx.Conn) {
	t.Helper()
	dsn := os.Getenv("API_POSTGRES_URL")
	if dsn == "" {
		dsn = defaultPostgresTestURL
	}
	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	conn, err := pgx.ConnectConfig(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return cfg, conn
}

func dropDatabaseOnCleanup(t *testing.T, conn *pgx.Conn, name string) {
	t.Helper()
	t.Cleanup(func() {
		_, err := conn.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		assert.NoError(t, err)
	})
}

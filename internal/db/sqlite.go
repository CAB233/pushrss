package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// DB wraps a SQLite *sql.DB connection configured for PushRSS.
type DB struct {
	sqlDB *sql.DB
	path  string
}

// Open opens a SQLite database at path (or ":memory:") with PushRSS pragmas
// (foreign_keys=ON, busy_timeout=5000, journal_mode=WAL) and serialized pool
// access to avoid intra-process SQLITE_BUSY errors.
func Open(path string) (*DB, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("数据库路径不能为空")
	}
	sqlDB, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}
	// Single connection keeps connection-scoped PRAGMAs (foreign_keys, busy_timeout)
	// consistent across all queries, works identically for :memory: and file DBs,
	// and prevents intra-process SQLITE_BUSY write-upgrade deadlocks.
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	sqlDB.SetConnMaxLifetime(0)

	ctx := context.Background()
	for _, pragma := range []string{
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 5000",
		"PRAGMA journal_mode = WAL",
	} {
		if _, err := sqlDB.ExecContext(ctx, pragma); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("初始化 SQLite %s 失败: %w", pragma, err)
		}
	}

	return &DB{sqlDB: sqlDB, path: path}, nil
}

// SQLDB returns the underlying *sql.DB handle.
func (d *DB) SQLDB() *sql.DB {
	return d.sqlDB
}

// Path returns the path passed to Open.
func (d *DB) Path() string {
	return d.path
}

// Close closes the underlying database connection.
func (d *DB) Close() error {
	if d == nil || d.sqlDB == nil {
		return nil
	}
	return d.sqlDB.Close()
}

// Migration represents a named SQL migration file.
type Migration struct {
	Name string
	SQL  string
}

// EmbeddedMigrations returns the embedded SQL migrations sorted lexicographically.
func EmbeddedMigrations() ([]Migration, error) {
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return nil, fmt.Errorf("读取内嵌迁移目录失败: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".sql") {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	migrations := make([]Migration, 0, len(names))
	for _, name := range names {
		data, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			return nil, fmt.Errorf("读取迁移文件 %s 失败: %w", name, err)
		}
		migrations = append(migrations, Migration{Name: name, SQL: string(data)})
	}
	return migrations, nil
}

// Migrate applies all embedded SQL migrations in order.
func (d *DB) Migrate(ctx context.Context) error {
	migrations, err := EmbeddedMigrations()
	if err != nil {
		return err
	}
	return MigrateWith(ctx, d.sqlDB, migrations)
}

// MigrateWith runs the provided migrations against sqlDB, tracking applied names
// in pushrss_migrations with each migration committed in its own BEGIN IMMEDIATE transaction.
func MigrateWith(ctx context.Context, sqlDB *sql.DB, migrations []Migration) error {
	if _, err := sqlDB.ExecContext(
		ctx,
		"CREATE TABLE IF NOT EXISTS pushrss_migrations (name TEXT PRIMARY KEY NOT NULL)",
	); err != nil {
		return fmt.Errorf("创建迁移记录表失败: %w", err)
	}
	for _, m := range migrations {
		err := withImmediateTx(ctx, sqlDB, func(conn *sql.Conn) error {
			var existing string
			err := conn.QueryRowContext(
				ctx,
				"SELECT name FROM pushrss_migrations WHERE name = ?",
				m.Name,
			).Scan(&existing)
			if err == nil {
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if _, err := conn.ExecContext(ctx, m.SQL); err != nil {
				return fmt.Errorf("执行迁移 %s 失败: %w", m.Name, err)
			}
			if _, err := conn.ExecContext(
				ctx,
				"INSERT INTO pushrss_migrations(name) VALUES (?)",
				m.Name,
			); err != nil {
				return fmt.Errorf("记录迁移 %s 失败: %w", m.Name, err)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// Backup creates an online consistent snapshot of the open database using VACUUM INTO
// and verifies the resulting file with PRAGMA integrity_check.
func (d *DB) Backup(ctx context.Context, destPath string) error {
	if strings.TrimSpace(destPath) == "" {
		return errors.New("备份目标路径不能为空")
	}
	destAbs, err := filepath.Abs(destPath)
	if err != nil {
		return fmt.Errorf("解析备份路径失败: %w", err)
	}
	if d.path != ":memory:" && !strings.HasPrefix(d.path, "file::memory:") {
		srcAbs, err := filepath.Abs(d.path)
		if err == nil && srcAbs == destAbs {
			return errors.New("备份目标路径不能与源数据库相同")
		}
	}
	if _, err := os.Stat(destAbs); err == nil {
		return fmt.Errorf("备份文件已存在：%s", destAbs)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("检查备份目标失败: %w", err)
	}

	if _, err := d.sqlDB.ExecContext(ctx, "VACUUM INTO ?", destAbs); err != nil {
		return fmt.Errorf("执行 VACUUM INTO 失败: %w", err)
	}

	if err := verifySnapshotIntegrity(ctx, destAbs); err != nil {
		return err
	}
	return nil
}

// BackupFile creates a consistent snapshot from an existing SQLite database file
// and verifies the snapshot with PRAGMA integrity_check.
func BackupFile(ctx context.Context, srcPath, destPath string) error {
	if strings.TrimSpace(srcPath) == "" || strings.TrimSpace(destPath) == "" {
		return errors.New("源数据库与备份目标路径不能为空")
	}
	srcAbs, err := filepath.Abs(srcPath)
	if err != nil {
		return fmt.Errorf("解析源数据库路径失败: %w", err)
	}
	destAbs, err := filepath.Abs(destPath)
	if err != nil {
		return fmt.Errorf("解析备份路径失败: %w", err)
	}
	if srcAbs == destAbs {
		return errors.New("备份目标路径不能与源数据库相同")
	}
	info, err := os.Stat(srcAbs)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("数据库文件无效：%s", srcAbs)
	}
	if _, err := os.Stat(destAbs); err == nil {
		return fmt.Errorf("备份文件已存在：%s", destAbs)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("检查备份目标失败: %w", err)
	}

	sqlDB, err := sql.Open("sqlite", srcAbs)
	if err != nil {
		return fmt.Errorf("打开源数据库失败: %w", err)
	}
	sqlDB.SetMaxOpenConns(1)
	defer sqlDB.Close()

	if _, err := sqlDB.ExecContext(ctx, "PRAGMA busy_timeout = 5000"); err != nil {
		return fmt.Errorf("设置 busy_timeout 失败: %w", err)
	}
	if _, err := sqlDB.ExecContext(ctx, "VACUUM INTO ?", destAbs); err != nil {
		return fmt.Errorf("执行 VACUUM INTO 失败: %w", err)
	}
	return verifySnapshotIntegrity(ctx, destAbs)
}

func verifySnapshotIntegrity(ctx context.Context, snapshotPath string) error {
	snap, err := sql.Open("sqlite", snapshotPath)
	if err != nil {
		return fmt.Errorf("打开备份快照失败: %w", err)
	}
	snap.SetMaxOpenConns(1)
	defer snap.Close()

	if _, err := snap.ExecContext(ctx, "PRAGMA query_only = ON"); err != nil {
		return fmt.Errorf("设置只读校验失败: %w", err)
	}
	rows, err := snap.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return fmt.Errorf("执行完整性校验失败: %w", err)
	}
	defer rows.Close()

	var results []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return fmt.Errorf("读取完整性校验结果失败: %w", err)
		}
		results = append(results, line)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("遍历完整性校验结果失败: %w", err)
	}
	if len(results) != 1 || results[0] != "ok" {
		return fmt.Errorf("备份完整性校验失败：%s", strings.Join(results, "; "))
	}
	return nil
}

// IsUniqueError reports whether err is a SQLite UNIQUE constraint violation.
func IsUniqueError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// withImmediateTx executes fn inside a BEGIN IMMEDIATE transaction on a dedicated connection.
func withImmediateTx(ctx context.Context, sqlDB *sql.DB, fn func(*sql.Conn) error) error {
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}

	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()

	if err := fn(conn); err != nil {
		return err
	}
	if _, err := conn.ExecContext(context.Background(), "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

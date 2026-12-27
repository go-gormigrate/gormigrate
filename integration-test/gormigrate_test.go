package gormigrate_test

import (
	"errors"
	"testing"

	_ "github.com/joho/godotenv/autoload"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/go-gormigrate/gormigrate/v2"
)

type dialect struct {
	name   string
	driver gorm.Dialector
	// Not all databases support transactional DDL statements
	supportsAtomicDDL bool
}

type dialectList []dialect

func (dl dialectList) withTransactionSupport() dialectList {
	filtered := dialectList{}
	for _, d := range dl {
		if d.supportsAtomicDDL {
			filtered = append(filtered, d)
		}
	}
	return filtered
}

func (dl dialectList) forEachDB(t *testing.T, fn func(gormdb *gorm.DB)) {
	for _, dia := range dl {
		// Ensure defers are not stacked up for each DB
		func(dia dialect) {
			db, err := gorm.Open(dia.driver, &gorm.Config{})
			require.NoError(t, err, "Could not connect to database %s, %v", dia.name, err)

			// ensure database is clean before running test
			assert.NoError(t, db.Migrator().DropTable("migrations", "people", "pets"))

			fn(db)
		}(dia)
	}
}

var dialects dialectList

var migrations = []*gormigrate.Migration{
	{
		ID: "201608301400",
		Migrate: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&Person{})
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Migrator().DropTable("people")
		},
	},
	{
		ID: "201608301430",
		Migrate: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&Pet{})
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Migrator().DropTable("pets")
		},
	},
}

var extendedMigrations = append(migrations, &gormigrate.Migration{
	ID: "201807221927",
	Migrate: func(tx *gorm.DB) error {
		return tx.AutoMigrate(&Book{})
	},
	Rollback: func(tx *gorm.DB) error {
		return tx.Migrator().DropTable("books")
	},
})

var failingMigration = []*gormigrate.Migration{
	{
		ID: "201904231300",
		Migrate: func(tx *gorm.DB) error {
			if err := tx.AutoMigrate(&Book{}); err != nil {
				return err
			}
			return errors.New("this transaction should be rolled back")
		},
		Rollback: func(tx *gorm.DB) error {
			return nil
		},
	},
}

type Person struct {
	gorm.Model
	Name string
}

type Pet struct {
	gorm.Model
	Name     string
	PersonID int
}

type Book struct {
	gorm.Model
	Name     string
	PersonID int
}

func TestMigration(t *testing.T) {
	dialects.forEachDB(t, func(db *gorm.DB) {
		m := gormigrate.New(db, gormigrate.DefaultOptions, migrations)

		err := m.Migrate()
		assert.NoError(t, err)
		assert.True(t, db.Migrator().HasTable(&Person{}))
		assert.True(t, db.Migrator().HasTable(&Pet{}))
		assert.Equal(t, int64(2), tableCount(t, db, "migrations"))

		err = m.RollbackLast()
		assert.NoError(t, err)
		assert.True(t, db.Migrator().HasTable(&Person{}))
		assert.False(t, db.Migrator().HasTable(&Pet{}))
		assert.Equal(t, int64(1), tableCount(t, db, "migrations"))

		err = m.RollbackLast()
		assert.NoError(t, err)
		assert.False(t, db.Migrator().HasTable(&Person{}))
		assert.False(t, db.Migrator().HasTable(&Pet{}))
		assert.Equal(t, int64(0), tableCount(t, db, "migrations"))
	})
}

func TestListMigrations(t *testing.T) {
	dialects.forEachDB(t, func(db *gorm.DB) {
		// Keep the IDs out of lexical order and leave a gap in the history.
		noop := func(*gorm.DB) error { return nil }
		steps := []*gormigrate.Migration{
			{ID: "z", Migrate: noop, Rollback: noop},
			{ID: "a", Migrate: noop, Rollback: noop},
			{ID: "b", Migrate: noop, Rollback: noop},
		}
		opts := &gormigrate.Options{TableName: "migration_history", IDColumnName: "version", UseTransaction: true}
		require.NoError(t, db.Migrator().DropTable(opts.TableName))
		defer func() { assert.NoError(t, db.Migrator().DropTable(opts.TableName)) }()

		m := gormigrate.New(db, opts, steps)
		status, err := m.ListMigrations()
		require.Error(t, err)
		assert.Nil(t, status)
		assert.False(t, db.Migrator().HasTable(opts.TableName))

		require.NoError(t, gormigrate.New(db, opts, []*gormigrate.Migration{steps[0], steps[2]}).Migrate())
		want := []gormigrate.MigrationStatus{
			{ID: "z", Applied: true},
			{ID: "a", Applied: false},
			{ID: "b", Applied: true},
		}
		status, err = m.ListMigrations()
		require.NoError(t, err)
		assert.Equal(t, want, status)
		assert.Equal(t, int64(2), tableCount(t, db, opts.TableName))

		require.NoError(t, m.RollbackLast())
		want[2].Applied = false
		status, err = m.ListMigrations()
		require.NoError(t, err)
		assert.Equal(t, want, status)

		require.NoError(t, m.RollbackLast())
		want[0].Applied = false
		status, err = m.ListMigrations()
		require.NoError(t, err)
		assert.Equal(t, want, status)
	})
}

func TestListMigrationsWithInitSchema(t *testing.T) {
	dialects.forEachDB(t, func(db *gorm.DB) {
		opts := &gormigrate.Options{ValidateUnknownMigrations: true}
		m := gormigrate.New(db, opts, migrations)
		m.InitSchema(func(tx *gorm.DB) error { return nil })
		require.NoError(t, m.Migrate())

		// The internal schema marker is neither a migration nor an unknown ID.
		status, err := m.ListMigrations()
		require.NoError(t, err)
		assert.Equal(t, []gormigrate.MigrationStatus{
			{ID: migrations[0].ID, Applied: true},
			{ID: migrations[1].ID, Applied: true},
		}, status)

		subset := gormigrate.New(db, opts, migrations[:1])
		status, err = subset.ListMigrations()
		require.ErrorIs(t, err, gormigrate.ErrUnknownPastMigration)
		assert.Nil(t, status)

		opts.ValidateUnknownMigrations = false
		status, err = subset.ListMigrations()
		require.NoError(t, err)
		assert.Equal(t, []gormigrate.MigrationStatus{{ID: migrations[0].ID, Applied: true}}, status)
	})
}

func TestListMigrationsRejectsInvalidIDs(t *testing.T) {
	dialects.forEachDB(t, func(db *gorm.DB) {
		for _, tt := range []struct {
			steps []*gormigrate.Migration
			err   error
		}{
			{nil, gormigrate.ErrNoMigrationDefined},
			{[]*gormigrate.Migration{{}}, gormigrate.ErrMissingID},
			{[]*gormigrate.Migration{{ID: "SCHEMA_INIT"}}, &gormigrate.ReservedIDError{ID: "SCHEMA_INIT"}},
			{[]*gormigrate.Migration{{ID: "a"}, {ID: "a"}}, &gormigrate.DuplicatedIDError{ID: "a"}},
		} {
			status, err := gormigrate.New(db, nil, tt.steps).ListMigrations()
			assert.Equal(t, tt.err, err)
			assert.Nil(t, status)
		}
		assert.False(t, db.Migrator().HasTable("migrations"))
	})
}

func TestMigrateTo(t *testing.T) {
	dialects.forEachDB(t, func(db *gorm.DB) {
		m := gormigrate.New(db, gormigrate.DefaultOptions, extendedMigrations)

		err := m.MigrateTo("201608301430")
		assert.NoError(t, err)
		assert.True(t, db.Migrator().HasTable(&Person{}))
		assert.True(t, db.Migrator().HasTable(&Pet{}))
		assert.False(t, db.Migrator().HasTable(&Book{}))
		assert.Equal(t, int64(2), tableCount(t, db, "migrations"))
	})
}

func TestRollbackTo(t *testing.T) {
	dialects.forEachDB(t, func(db *gorm.DB) {
		m := gormigrate.New(db, gormigrate.DefaultOptions, extendedMigrations)

		// First, apply all migrations.
		err := m.Migrate()
		assert.NoError(t, err)
		assert.True(t, db.Migrator().HasTable(&Person{}))
		assert.True(t, db.Migrator().HasTable(&Pet{}))
		assert.True(t, db.Migrator().HasTable(&Book{}))
		assert.Equal(t, int64(3), tableCount(t, db, "migrations"))

		// Rollback to the first migration: only the last 2 migrations are expected to be rolled back.
		err = m.RollbackTo("201608301400")
		assert.NoError(t, err)
		assert.True(t, db.Migrator().HasTable(&Person{}))
		assert.False(t, db.Migrator().HasTable(&Pet{}))
		assert.False(t, db.Migrator().HasTable(&Book{}))
		assert.Equal(t, int64(1), tableCount(t, db, "migrations"))
	})
}

// If initSchema is defined, but no migrations are provided,
// then initSchema is executed.
func TestInitSchemaNoMigrations(t *testing.T) {
	dialects.forEachDB(t, func(db *gorm.DB) {
		m := gormigrate.New(db, gormigrate.DefaultOptions, []*gormigrate.Migration{})
		m.InitSchema(func(tx *gorm.DB) error {
			if err := tx.AutoMigrate(&Person{}); err != nil {
				return err
			}
			if err := tx.AutoMigrate(&Pet{}); err != nil {
				return err
			}
			return nil
		})

		assert.NoError(t, m.Migrate())
		assert.True(t, db.Migrator().HasTable(&Person{}))
		assert.True(t, db.Migrator().HasTable(&Pet{}))
		assert.Equal(t, int64(1), tableCount(t, db, "migrations"))
	})
}

// If initSchema is defined and migrations are provided,
// then initSchema is executed and the migration IDs are stored,
// even though the relevant migrations are not applied.
func TestInitSchemaWithMigrations(t *testing.T) {
	dialects.forEachDB(t, func(db *gorm.DB) {
		m := gormigrate.New(db, gormigrate.DefaultOptions, migrations)
		m.InitSchema(func(tx *gorm.DB) error {
			if err := tx.AutoMigrate(&Person{}); err != nil {
				return err
			}
			return nil
		})

		assert.NoError(t, m.Migrate())
		assert.True(t, db.Migrator().HasTable(&Person{}))
		assert.False(t, db.Migrator().HasTable(&Pet{}))
		assert.Equal(t, int64(3), tableCount(t, db, "migrations"))
	})
}

// If the schema has already been initialised,
// then initSchema() is not executed, even if defined.
func TestInitSchemaAlreadyInitialised(t *testing.T) {
	type Car struct {
		gorm.Model
	}

	dialects.forEachDB(t, func(db *gorm.DB) {
		m := gormigrate.New(db, gormigrate.DefaultOptions, []*gormigrate.Migration{})

		// Migrate with empty initialisation
		m.InitSchema(func(tx *gorm.DB) error {
			return nil
		})
		assert.NoError(t, m.Migrate())

		// Then migrate again, this time with a non empty initialisation
		// This second initialisation should not happen!
		m.InitSchema(func(tx *gorm.DB) error {
			if err := tx.AutoMigrate(&Car{}); err != nil {
				return err
			}
			return nil
		})
		assert.NoError(t, m.Migrate())

		assert.False(t, db.Migrator().HasTable(&Car{}))
		assert.Equal(t, int64(1), tableCount(t, db, "migrations"))
	})
}

// If the schema has not already been initialised,
// but any other migration has already been applied,
// then initSchema() is not executed, even if defined.
func TestInitSchemaExistingMigrations(t *testing.T) {
	type Car struct {
		gorm.Model
	}

	dialects.forEachDB(t, func(db *gorm.DB) {
		m := gormigrate.New(db, gormigrate.DefaultOptions, migrations)

		// Migrate without initialisation
		assert.NoError(t, m.Migrate())

		// Then migrate again, this time with a non empty initialisation
		// This initialisation should not happen!
		m.InitSchema(func(tx *gorm.DB) error {
			if err := tx.AutoMigrate(&Car{}); err != nil {
				return err
			}
			return nil
		})
		assert.NoError(t, m.Migrate())

		assert.False(t, db.Migrator().HasTable(&Car{}))
		assert.Equal(t, int64(2), tableCount(t, db, "migrations"))
	})
}

func TestMigrationIDDoesNotExist(t *testing.T) {
	dialects.forEachDB(t, func(db *gorm.DB) {
		m := gormigrate.New(db, gormigrate.DefaultOptions, migrations)
		assert.Equal(t, gormigrate.ErrMigrationIDDoesNotExist, m.MigrateTo("1234"))
		assert.Equal(t, gormigrate.ErrMigrationIDDoesNotExist, m.RollbackTo("1234"))
		assert.Equal(t, gormigrate.ErrMigrationIDDoesNotExist, m.MigrateTo(""))
		assert.Equal(t, gormigrate.ErrMigrationIDDoesNotExist, m.RollbackTo(""))
	})
}

func TestMissingID(t *testing.T) {
	dialects.forEachDB(t, func(db *gorm.DB) {
		migrationsMissingID := []*gormigrate.Migration{
			{
				Migrate: func(tx *gorm.DB) error {
					return nil
				},
			},
		}

		m := gormigrate.New(db, gormigrate.DefaultOptions, migrationsMissingID)
		assert.Equal(t, gormigrate.ErrMissingID, m.Migrate())
	})
}

func TestReservedID(t *testing.T) {
	dialects.forEachDB(t, func(db *gorm.DB) {
		migrationsReservedID := []*gormigrate.Migration{
			{
				ID: "SCHEMA_INIT",
				Migrate: func(tx *gorm.DB) error {
					return nil
				},
			},
		}

		m := gormigrate.New(db, gormigrate.DefaultOptions, migrationsReservedID)
		_, isReservedIDError := m.Migrate().(*gormigrate.ReservedIDError)
		assert.True(t, isReservedIDError)
	})
}

func TestDuplicatedID(t *testing.T) {
	dialects.forEachDB(t, func(db *gorm.DB) {
		migrationsDuplicatedID := []*gormigrate.Migration{
			{
				ID: "201705061500",
				Migrate: func(tx *gorm.DB) error {
					return nil
				},
			},
			{
				ID: "201705061500",
				Migrate: func(tx *gorm.DB) error {
					return nil
				},
			},
		}

		m := gormigrate.New(db, gormigrate.DefaultOptions, migrationsDuplicatedID)
		_, isDuplicatedIDError := m.Migrate().(*gormigrate.DuplicatedIDError)
		assert.True(t, isDuplicatedIDError)
	})
}

func TestEmptyMigrationList(t *testing.T) {
	dialects.forEachDB(t, func(db *gorm.DB) {
		t.Run("with empty list", func(t *testing.T) {
			m := gormigrate.New(db, gormigrate.DefaultOptions, []*gormigrate.Migration{})
			err := m.Migrate()
			assert.Equal(t, gormigrate.ErrNoMigrationDefined, err)
		})

		t.Run("with nil list", func(t *testing.T) {
			m := gormigrate.New(db, gormigrate.DefaultOptions, nil)
			err := m.Migrate()
			assert.Equal(t, gormigrate.ErrNoMigrationDefined, err)
		})
	})
}

func TestMigration_WithUseTransactions(t *testing.T) {
	options := gormigrate.DefaultOptions
	options.UseTransaction = true

	dialects.withTransactionSupport().forEachDB(t, func(db *gorm.DB) {
		m := gormigrate.New(db, options, migrations)

		err := m.Migrate()
		require.NoError(t, err)
		assert.True(t, db.Migrator().HasTable(&Person{}))
		assert.True(t, db.Migrator().HasTable(&Pet{}))
		assert.Equal(t, int64(2), tableCount(t, db, "migrations"))

		err = m.RollbackLast()
		require.NoError(t, err)
		assert.True(t, db.Migrator().HasTable(&Person{}))
		assert.False(t, db.Migrator().HasTable(&Pet{}))
		assert.Equal(t, int64(1), tableCount(t, db, "migrations"))

		err = m.RollbackLast()
		require.NoError(t, err)
		assert.False(t, db.Migrator().HasTable(&Person{}))
		assert.False(t, db.Migrator().HasTable(&Pet{}))
		assert.Equal(t, int64(0), tableCount(t, db, "migrations"))
	})
}

func TestMigration_WithUseTransactionsShouldRollback(t *testing.T) {
	options := gormigrate.DefaultOptions
	options.UseTransaction = true

	dialects.withTransactionSupport().forEachDB(t, func(db *gorm.DB) {
		assert.True(t, true)
		m := gormigrate.New(db, options, failingMigration)

		// Migration should return an error and not leave around a Book table
		err := m.Migrate()
		assert.Error(t, err)
		assert.False(t, db.Migrator().HasTable(&Book{}))
	})
}

func TestUnexpectedMigrationEnabled(t *testing.T) {
	dialects.forEachDB(t, func(db *gorm.DB) {
		options := gormigrate.DefaultOptions
		options.ValidateUnknownMigrations = true
		m := gormigrate.New(db, options, migrations)

		// Migrate without initialisation
		assert.NoError(t, m.Migrate())

		// Try with fewer migrations. Should fail as we see a migration in the db that
		// we don't recognise any more
		n := gormigrate.New(db, gormigrate.DefaultOptions, migrations[:1])
		assert.Equal(t, gormigrate.ErrUnknownPastMigration, n.Migrate())
	})
}

func TestUnexpectedMigrationDisabled(t *testing.T) {
	dialects.forEachDB(t, func(db *gorm.DB) {
		options := gormigrate.DefaultOptions
		options.ValidateUnknownMigrations = false
		m := gormigrate.New(db, options, migrations)

		// Migrate without initialisation
		assert.NoError(t, m.Migrate())

		// Try with fewer migrations. Should pass as we see a migration in the db that
		// we don't recognise any more, but the validation defaults off
		n := gormigrate.New(db, gormigrate.DefaultOptions, migrations[:1])
		assert.NoError(t, n.Migrate())
	})
}

func tableCount(t *testing.T, db *gorm.DB, tableName string) (count int64) {
	assert.NoError(t, db.Table(tableName).Count(&count).Error)
	return
}

package gormtool

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thor0155/go-framework/testenv"
)

var mysql testenv.MySQL

func TestMain(m *testing.M) {
	code := m.Run()
	mysql.Stop()
	os.Exit(code)
}

type takeRow struct {
	ID   uint64 `gorm:"primaryKey"`
	Name string `gorm:"size:32"`
}

func TestTake(t *testing.T) {
	db := mysql.DB(t)
	require.NoError(t, db.Migrator().DropTable(&takeRow{}))
	require.NoError(t, db.AutoMigrate(&takeRow{}))
	require.NoError(t, db.Create(&takeRow{ID: 1, Name: "a"}).Error)

	got, err := Take[takeRow](db.Where("id = ?", 1))
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "a", got.Name)

	got, err = Take[takeRow](db.Where("id = ?", 2))
	require.NoError(t, err)
	assert.Nil(t, got, "a missing row is nil, not an error")

	_, err = Take[takeRow](db.Where("no_such_column = 1"))
	assert.Error(t, err, "a query error is returned")
}

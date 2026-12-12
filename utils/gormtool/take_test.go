package gormtool

import (
	"os"
	"testing"

	"github.com/thor0155/go-framework/internal/testenv"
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
	if err := db.Migrator().DropTable(&takeRow{}); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&takeRow{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&takeRow{ID: 1, Name: "a"}).Error; err != nil {
		t.Fatal(err)
	}

	got, err := Take[takeRow](db.Where("id = ?", 1))
	if err != nil || got == nil || got.Name != "a" {
		t.Fatalf("found: %+v %v", got, err)
	}
	got, err = Take[takeRow](db.Where("id = ?", 2))
	if err != nil || got != nil {
		t.Fatalf("missing: %+v %v", got, err)
	}
	if _, err = Take[takeRow](db.Where("no_such_column = 1")); err == nil {
		t.Fatal("want the query error")
	}
}

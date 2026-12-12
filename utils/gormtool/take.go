package gormtool

import (
	"github.com/cockroachdb/errors"
	"gorm.io/gorm"
)

// Take returns the first row q matches, or (nil, nil) when none does.
func Take[T any](q *gorm.DB) (*T, error) {
	var v T
	err := q.Take(&v).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &v, nil
}

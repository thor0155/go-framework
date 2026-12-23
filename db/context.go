package db

import (
	"context"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

type Context struct {
	context.Context
	gorm        *gorm.DB
	redisClient redis.UniversalClient
}

type gormKey struct{}
type redisKey struct{}

func NewContext(parent context.Context) *Context {
	return &Context{
		Context: parent,
	}
}

func (c *Context) WithGorm(db *gorm.DB) *Context {
	c.gorm = db.WithContext(c.Context)
	return c
}

func (c *Context) WithRedis(redisClient redis.UniversalClient) *Context {
	c.redisClient = redisClient
	return c
}

func (c *Context) GetGorm() *gorm.DB {
	return c.gorm
}

func (c *Context) GetRedis() redis.UniversalClient {
	return c.redisClient
}

func WithGorm(parent context.Context, db *gorm.DB) context.Context {
	return context.WithValue(parent, gormKey{}, db.WithContext(parent))
}

func WithRedis(parent context.Context, redisClient redis.UniversalClient) context.Context {
	return context.WithValue(parent, redisKey{}, redisClient)
}

func GetGorm(ctx context.Context) *gorm.DB {
	if dbCtx, ok := ctx.(*Context); ok {
		return dbCtx.gorm
	} else {
		return ctx.Value(gormKey{}).(*gorm.DB)
	}
}

func GetRedis(ctx context.Context) redis.UniversalClient {
	if dbCtx, ok := ctx.(*Context); ok {
		return dbCtx.redisClient
	} else {
		return ctx.Value(redisKey{}).(redis.UniversalClient)
	}
}

// Package mongodbtest starts a MongoDB container (testcontainers) behind the
// mongodb.DB interface, for tests. Only tests should import it: it builds
// the Docker client.
package mongodbtest

import (
	"context"

	"github.com/cockroachdb/errors"
	tcmongodb "github.com/testcontainers/testcontainers-go/modules/mongodb"
	"github.com/thor0155/go-framework/db/mongodb"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

type mockMongoDB struct {
	client          *mongo.Client
	mongoC          *tcmongodb.MongoDBContainer
	name            string
	defaultDatabase *mongo.Database
}

// Database implements [mongodb.DB].
func (m *mockMongoDB) Database() *mongo.Database {
	return m.defaultDatabase
}

// Close implements [mongodb.DB].
func (m *mockMongoDB) Close(ctx context.Context) error {
	if m.client == nil {
		return nil
	}
	defer m.mongoC.Terminate(ctx)
	if err := errors.WithStack(m.client.Disconnect(ctx)); err != nil {
		return err
	}
	return nil
}

// Active implements [mongodb.DB].
func (m *mockMongoDB) Active() bool {
	return true
}

func (m *mockMongoDB) Client() *mongo.Client {
	return m.client
}

func (m *mockMongoDB) Phase() int {
	return 1
}

// Init implements [mongodb.DB].
func (m *mockMongoDB) Init() error {
	ctx := context.Background()
	var (
		uri string
		err error
	)
	if m.mongoC, err = tcmongodb.Run(ctx, "mongo:8"); err != nil {
		return err
	}
	if uri, err = m.mongoC.ConnectionString(ctx); err != nil {
		return err
	}

	if m.client, err = mongo.Connect(options.Client().ApplyURI(uri)); err != nil {
		return errors.WithStack(err)
	}
	m.defaultDatabase = m.client.Database("test")
	return nil
}

// Name implements [mongodb.DB].
func (m *mockMongoDB) Name() string {
	return m.name
}

// New is a mongodb.DB whose Init starts a mongo:8 container and connects to
// its "test" database; Close stops the container.
func New() mongodb.DB {
	name := "mock_mongodb"
	return &mockMongoDB{
		name: name,
	}
}

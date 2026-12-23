package mongodbtest_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/thor0155/go-framework/db/mongodb"
	"github.com/thor0155/go-framework/db/mongodb/mongodbtest"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestNewStartsAMongoDB(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a container")
	}
	testcontainers.SkipIfProviderIsNotHealthy(t)

	var m mongodb.DB = mongodbtest.New()
	require.True(t, m.Active())
	require.NoError(t, m.Init())
	t.Cleanup(func() { require.NoError(t, m.Close(context.Background())) })

	ctx := context.Background()
	coll := m.Database().Collection("things")
	_, err := coll.InsertOne(ctx, bson.M{"name": "a"})
	require.NoError(t, err)
	var got struct{ Name string }
	require.NoError(t, coll.FindOne(ctx, bson.M{"name": "a"}).Decode(&got))
	require.Equal(t, "a", got.Name)

	ctx = mongodb.WithClient(ctx, m.Client())
	require.Same(t, m.Client(), mongodb.ClientFrom(ctx))
	require.Nil(t, mongodb.ClientFrom(context.Background()))
}

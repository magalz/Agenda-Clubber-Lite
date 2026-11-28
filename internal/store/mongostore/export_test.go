package mongostore

import (
	"context"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
)

// What the external tests (package mongostore_test) may reach.

var RequireReplicaSet = requireReplicaSet

// DB is the database of the store, for tests that look at the collections.
func (s *Store) DB() *mongo.Database { return s.db }

// OperationTimeout is the deadline Open gives every operation.
const OperationTimeout = operationTimeout

// OpenWithTimeout is Open with another operation timeout, so a test need not
// wait the real one.
func OpenWithTimeout(ctx context.Context, uri, dbName string, timeout time.Duration) (*Store, error) {
	return open(ctx, uri, dbName, timeout)
}

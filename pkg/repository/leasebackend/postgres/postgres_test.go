package postgres

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/pkg/database/postgres/sqlc"
	"github.com/kubeshop/testkube/pkg/repository/leasebackend"
	testpostgres "github.com/kubeshop/testkube/pkg/test/postgres"
	"github.com/kubeshop/testkube/pkg/utils/test"
)

// MockQueriesInterface implementation
type MockQueriesInterface struct {
	mock.Mock
}

func (m *MockQueriesInterface) FindLeaseById(ctx context.Context, leaseID string) (sqlc.Lease, error) {
	args := m.Called(ctx, leaseID)
	return args.Get(0).(sqlc.Lease), args.Error(1)
}

func (m *MockQueriesInterface) InsertLease(ctx context.Context, arg sqlc.InsertLeaseParams) (sqlc.Lease, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).(sqlc.Lease), args.Error(1)
}

func (m *MockQueriesInterface) UpdateLease(ctx context.Context, arg sqlc.UpdateLeaseParams) (sqlc.Lease, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).(sqlc.Lease), args.Error(1)
}

func createPostgresLeaseBackend(queries sqlc.LeaseBackendQueriesInterface, db sqlc.DatabaseInterface) *PostgresLeaseBackend {
	return &PostgresLeaseBackend{
		db:      db,
		queries: queries,
	}
}

func TestPostgresLeaseBackend_TryAcquire(t *testing.T) {
	t.Run("AcquireNewLease", func(t *testing.T) {
		// Arrange
		mockQueries := &MockQueriesInterface{}
		backend := createPostgresLeaseBackend(mockQueries, nil)

		ctx := context.Background()
		id := "test-identifier"
		clusterID := "test-cluster"
		leaseID := "lease-test-cluster"

		// Mock lease not found, then successful insert
		mockQueries.On("FindLeaseById", ctx, leaseID).Return(sqlc.Lease{}, pgx.ErrNoRows)

		expectedLease := sqlc.Lease{
			ID:         leaseID,
			Identifier: id,
			ClusterID:  clusterID,
			AcquiredAt: toPgTimestamp(time.Now()),
			RenewedAt:  toPgTimestamp(time.Now()),
		}
		mockQueries.On("InsertLease", ctx, mock.AnythingOfType("sqlc.InsertLeaseParams")).Return(expectedLease, nil)
		mockQueries.On("UpdateLease", ctx, mock.AnythingOfType("sqlc.UpdateLeaseParams")).Return(expectedLease, nil)

		// Act
		acquired, err := backend.TryAcquire(ctx, id, clusterID)

		// Assert
		assert.NoError(t, err)
		assert.True(t, acquired)
		mockQueries.AssertExpectations(t)
	})

	t.Run("AcquireExistingValidLease", func(t *testing.T) {
		// Arrange
		mockQueries := &MockQueriesInterface{}
		backend := createPostgresLeaseBackend(mockQueries, nil)

		ctx := context.Background()
		id := "test-identifier"
		clusterID := "test-cluster"
		leaseID := "lease-test-cluster"

		// Mock existing valid lease
		existingLease := sqlc.Lease{
			ID:         leaseID,
			Identifier: id,
			ClusterID:  clusterID,
			AcquiredAt: toPgTimestamp(time.Now().Add(-time.Minute)),
			RenewedAt:  toPgTimestamp(time.Now()), // Recent renewal
		}
		mockQueries.On("FindLeaseById", ctx, leaseID).Return(existingLease, nil)
		renewedLease := existingLease
		renewedLease.RenewedAt = toPgTimestamp(time.Now())
		mockQueries.On("UpdateLease", ctx, mock.AnythingOfType("sqlc.UpdateLeaseParams")).Return(renewedLease, nil)

		// Act
		acquired, err := backend.TryAcquire(ctx, id, clusterID)

		// Assert
		assert.NoError(t, err)
		assert.True(t, acquired)
		mockQueries.AssertExpectations(t)
	})

	t.Run("AcquireExpiredLease", func(t *testing.T) {
		// Arrange
		mockQueries := &MockQueriesInterface{}
		backend := createPostgresLeaseBackend(mockQueries, nil)

		ctx := context.Background()
		id := "test-identifier"
		clusterID := "test-cluster"
		leaseID := "lease-test-cluster"

		// Mock expired lease
		expiredLease := sqlc.Lease{
			ID:         leaseID,
			Identifier: "other-identifier",
			ClusterID:  clusterID,
			AcquiredAt: toPgTimestamp(time.Now().Add(-time.Hour)),
			RenewedAt:  toPgTimestamp(time.Now().Add(-leasebackend.DefaultMaxLeaseDuration).Add(-time.Minute)), // Expired
		}
		mockQueries.On("FindLeaseById", ctx, leaseID).Return(expiredLease, nil)

		// Mock successful update
		updatedLease := sqlc.Lease{
			ID:         leaseID,
			Identifier: id,
			ClusterID:  clusterID,
			AcquiredAt: toPgTimestamp(time.Now()),
			RenewedAt:  toPgTimestamp(time.Now()),
		}
		mockQueries.On("UpdateLease", ctx, mock.AnythingOfType("sqlc.UpdateLeaseParams")).Return(updatedLease, nil)

		// Act
		acquired, err := backend.TryAcquire(ctx, id, clusterID)

		// Assert
		assert.NoError(t, err)
		assert.True(t, acquired)
		mockQueries.AssertExpectations(t)
	})

	t.Run("FailToAcquireActiveLease", func(t *testing.T) {
		// Arrange
		mockQueries := &MockQueriesInterface{}
		backend := createPostgresLeaseBackend(mockQueries, nil)

		ctx := context.Background()
		id := "test-identifier"
		clusterID := "test-cluster"
		leaseID := "lease-test-cluster"

		// Mock active lease held by another identifier
		activeLease := sqlc.Lease{
			ID:         leaseID,
			Identifier: "other-identifier",
			ClusterID:  clusterID,
			AcquiredAt: toPgTimestamp(time.Now().Add(-time.Minute)),
			RenewedAt:  toPgTimestamp(time.Now()), // Recent renewal
		}
		mockQueries.On("FindLeaseById", ctx, leaseID).Return(activeLease, nil)

		// Act
		acquired, err := backend.TryAcquire(ctx, id, clusterID)

		// Assert
		assert.NoError(t, err)
		assert.False(t, acquired)
		mockQueries.AssertExpectations(t)
	})
}

func TestPostgresLeaseBackend_HolderRenewsOwnLease(t *testing.T) {
	mockQueries := &MockQueriesInterface{}
	backend := createPostgresLeaseBackend(mockQueries, nil)

	ctx := context.Background()
	id := "leader-1"
	clusterID := "cluster"
	leaseID := "lease-cluster"

	ownLease := sqlc.Lease{
		ID:         leaseID,
		Identifier: id,
		ClusterID:  clusterID,
		AcquiredAt: toPgTimestamp(time.Now().Add(-5 * time.Minute)),
		RenewedAt:  toPgTimestamp(time.Now().Add(-30 * time.Second)),
	}
	mockQueries.On("FindLeaseById", ctx, leaseID).Return(ownLease, nil)
	mockQueries.On("UpdateLease", ctx, mock.AnythingOfType("sqlc.UpdateLeaseParams")).Return(ownLease, nil)

	acquired, err := backend.TryAcquire(ctx, id, clusterID)

	assert.NoError(t, err)
	assert.True(t, acquired, "holder must keep leadership")
	mockQueries.AssertCalled(t, "UpdateLease", ctx, mock.AnythingOfType("sqlc.UpdateLeaseParams"))
}

func TestPostgresLeaseBackend_LostRaceConditionalUpdate(t *testing.T) {
	mockQueries := &MockQueriesInterface{}
	backend := createPostgresLeaseBackend(mockQueries, nil)

	ctx := context.Background()
	id := "test-identifier"
	clusterID := "test-cluster"
	leaseID := "lease-test-cluster"

	expiredLease := sqlc.Lease{
		ID:         leaseID,
		Identifier: "other-identifier",
		ClusterID:  clusterID,
		AcquiredAt: toPgTimestamp(time.Now().Add(-time.Hour)),
		RenewedAt:  toPgTimestamp(time.Now().Add(-leasebackend.DefaultMaxLeaseDuration).Add(-time.Minute)),
	}
	mockQueries.On("FindLeaseById", ctx, leaseID).Return(expiredLease, nil)
	mockQueries.On("UpdateLease", ctx, mock.AnythingOfType("sqlc.UpdateLeaseParams")).Return(sqlc.Lease{}, pgx.ErrNoRows)

	acquired, err := backend.TryAcquire(ctx, id, clusterID)

	assert.NoError(t, err)
	assert.False(t, acquired, "must not become leader when the conditional update matched no rows")
	mockQueries.AssertExpectations(t)
}

// queriesWithFindHook runs afterFind between the read and the conditional write of TryAcquire.
type queriesWithFindHook struct {
	sqlc.LeaseBackendQueriesInterface
	afterFind func()
}

func (q *queriesWithFindHook) FindLeaseById(ctx context.Context, leaseID string) (sqlc.Lease, error) {
	lease, err := q.LeaseBackendQueriesInterface.FindLeaseById(ctx, leaseID)
	q.afterFind()
	return lease, err
}

func insertTestLease(t *testing.T, queries sqlc.LeaseBackendQueriesInterface, holder, clusterID string, renewedAt time.Time) sqlc.Lease {
	t.Helper()
	lease, err := queries.InsertLease(t.Context(), sqlc.InsertLeaseParams{
		ID:         newLeaseID(clusterID),
		Identifier: holder,
		ClusterID:  clusterID,
		AcquiredAt: toPgTimestamp(renewedAt.Add(-time.Hour)),
		RenewedAt:  toPgTimestamp(renewedAt),
	})
	require.NoError(t, err)
	return lease
}

func TestPostgresLeaseBackend_TryAcquire_Integration(t *testing.T) {
	test.IntegrationTest(t)
	db, _ := testpostgres.PreparePostgresTestDatabase(t, "lease_acquire")
	queries := sqlc.New(db.Pool)

	const (
		caller  = "caller"
		other   = "other"
		valid   = leasebackend.DefaultMaxLeaseDuration / 4
		expired = 2 * leasebackend.DefaultMaxLeaseDuration
	)

	tests := []struct {
		name         string
		holder       string
		renewedAgo   time.Duration
		takeover     bool // The other instance acquires the lease between the read and the write of the caller.
		wantAcquired bool
		wantHolder   string
		wantRenewed  bool
		wantNewTerm  bool
	}{
		{name: "a free lease goes to the caller", wantAcquired: true, wantHolder: caller, wantRenewed: true, wantNewTerm: true},
		{name: "the holder renews a valid lease and keeps its term", holder: caller, renewedAgo: valid, wantAcquired: true, wantHolder: caller, wantRenewed: true},
		{name: "the holder renews an expired lease that nobody took", holder: caller, renewedAgo: expired, wantAcquired: true, wantHolder: caller, wantRenewed: true},
		{name: "a valid lease of another holder stays unchanged", holder: other, renewedAgo: valid, wantHolder: other},
		{name: "an expired lease of another holder moves to the caller", holder: other, renewedAgo: expired, wantAcquired: true, wantHolder: caller, wantRenewed: true, wantNewTerm: true},
		{name: "a stalled holder does not overwrite the instance that took over", holder: caller, renewedAgo: expired, takeover: true, wantHolder: other, wantRenewed: true, wantNewTerm: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clusterID := tt.name
			var before sqlc.Lease
			if tt.holder != "" {
				before = insertTestLease(t, queries, tt.holder, clusterID, time.Now().Add(-tt.renewedAgo))
			}
			backend := NewPostgresLeaseBackend(db.Pool, WithQueriesInterface(&queriesWithFindHook{
				LeaseBackendQueriesInterface: queries,
				afterFind: func() {
					if tt.takeover {
						acquired, err := NewPostgresLeaseBackend(db.Pool).TryAcquire(t.Context(), other, clusterID)
						require.NoError(t, err)
						require.True(t, acquired)
					}
				},
			}))

			acquired, err := backend.TryAcquire(t.Context(), caller, clusterID)

			require.NoError(t, err)
			assert.Equal(t, tt.wantAcquired, acquired)
			after, err := queries.FindLeaseById(t.Context(), newLeaseID(clusterID))
			require.NoError(t, err)
			assert.Equal(t, tt.wantHolder, after.Identifier)
			assert.Equal(t, clusterID, after.ClusterID)
			assert.Equal(t, tt.wantRenewed, after.RenewedAt.Time.After(before.RenewedAt.Time), "renewed_at moves forward")
			assert.Equal(t, tt.wantNewTerm, after.AcquiredAt.Time.After(before.AcquiredAt.Time), "acquired_at moves forward")
		})
	}
}

// TestPostgresLeaseBackend_TryAcquire_OneOfTwoTakersWins_Integration makes both takers read the
// expired lease before either of them writes. Only the condition of the update can then stop the second one.
func TestPostgresLeaseBackend_TryAcquire_OneOfTwoTakersWins_Integration(t *testing.T) {
	test.IntegrationTest(t)
	db, _ := testpostgres.PreparePostgresTestDatabase(t, "lease_takers")
	queries := sqlc.New(db.Pool)
	const clusterID = "cluster"
	insertTestLease(t, queries, "stopped-holder", clusterID, time.Now().Add(-2*leasebackend.DefaultMaxLeaseDuration))

	takers := [2]string{"taker-1", "taker-2"}
	var acquired [2]bool
	var errs [2]error
	var reads, done sync.WaitGroup
	reads.Add(len(takers))
	backend := NewPostgresLeaseBackend(db.Pool, WithQueriesInterface(&queriesWithFindHook{
		LeaseBackendQueriesInterface: queries,
		afterFind: func() {
			reads.Done()
			reads.Wait()
		},
	}))
	for i, taker := range takers {
		done.Go(func() {
			acquired[i], errs[i] = backend.TryAcquire(t.Context(), taker, clusterID)
		})
	}
	done.Wait()

	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	lease, err := queries.FindLeaseById(t.Context(), newLeaseID(clusterID))
	require.NoError(t, err)
	assert.Contains(t, takers, lease.Identifier)
	for i, taker := range takers {
		assert.Equal(t, lease.Identifier == taker, acquired[i], "only the stored holder acquires the lease: %s", taker)
	}
}

func TestLeaseStatus(t *testing.T) {
	tests := []struct {
		name              string
		lease             *sqlc.Lease
		id                string
		clusterID         string
		expectedAcquired  bool
		expectedRenewable bool
	}{
		{
			name:              "Nil lease",
			lease:             nil,
			id:                "test",
			clusterID:         "cluster",
			expectedAcquired:  false,
			expectedRenewable: false,
		},
		{
			name: "Expired lease",
			lease: &sqlc.Lease{
				Identifier: "other",
				ClusterID:  "cluster",
				RenewedAt:  toPgTimestamp(time.Now().Add(-leasebackend.DefaultMaxLeaseDuration).Add(-time.Minute)),
			},
			id:                "test",
			clusterID:         "cluster",
			expectedAcquired:  false,
			expectedRenewable: true,
		},
		{
			name: "My active lease",
			lease: &sqlc.Lease{
				Identifier: "test",
				ClusterID:  "cluster",
				RenewedAt:  toPgTimestamp(time.Now()),
			},
			id:                "test",
			clusterID:         "cluster",
			expectedAcquired:  true,
			expectedRenewable: true,
		},
		{
			name: "Other's active lease",
			lease: &sqlc.Lease{
				Identifier: "other",
				ClusterID:  "cluster",
				RenewedAt:  toPgTimestamp(time.Now()),
			},
			id:                "test",
			clusterID:         "cluster",
			expectedAcquired:  false,
			expectedRenewable: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			acquired, renewable := leaseStatus(tt.lease, tt.id, tt.clusterID)
			assert.Equal(t, tt.expectedAcquired, acquired)
			assert.Equal(t, tt.expectedRenewable, renewable)
		})
	}
}

func TestNewLeaseID(t *testing.T) {
	tests := []struct {
		clusterID string
		expected  string
	}{
		{"cluster1", "lease-cluster1"},
		{"test-cluster", "lease-test-cluster"},
		{"", "lease-"},
	}

	for _, tt := range tests {
		t.Run(tt.clusterID, func(t *testing.T) {
			result := newLeaseID(tt.clusterID)
			assert.Equal(t, tt.expected, result)
		})
	}
}

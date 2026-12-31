/*
Copyright The Helm Authors.
Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at
    http://www.apache.org/licenses/LICENSE-2.0
Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package driver

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	migrate "github.com/rubenv/sql-migrate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	rspb "helm.sh/helm/v4/internal/release/v2"
	"helm.sh/helm/v4/pkg/release"
	"helm.sh/helm/v4/pkg/release/common"
)

const recentTimestampTolerance = time.Second

func recentUnixTimestamp() sqlmock.Argument {
	return recentUnixTimestampArgument{}
}

type recentUnixTimestampArgument struct{}

func (recentUnixTimestampArgument) Match(value driver.Value) bool {
	var ts int64
	switch v := value.(type) {
	case int:
		ts = int64(v)
	case int64:
		ts = v
	default:
		return false
	}

	diff := time.Since(time.Unix(ts, 0))
	if diff < 0 {
		diff = -diff
	}

	return diff <= recentTimestampTolerance
}

func TestSQLName(t *testing.T) {
	sqlDriver, _ := newTestFixtureSQL(t)
	assert.Equal(t, SQLDriverName, sqlDriver.Name(), "Expected name to be %s, got %s", SQLDriverName, sqlDriver.Name())
}

func TestSQLGet(t *testing.T) {
	vers := int(1)
	name := "smug-pigeon"
	namespace := "default"
	key := testKey(name, vers)
	rel := releaseStub(name, vers, namespace, common.StatusDeployed)

	body, _ := encodeRelease(rel)

	sqlDriver, mock := newTestFixtureSQL(t)

	query := fmt.Sprintf(
		regexp.QuoteMeta("SELECT %s FROM %s WHERE %s = $1 AND %s = $2"),
		sqlReleaseTableBodyColumn,
		sqlReleaseTableName,
		sqlReleaseTableKeyColumn,
		sqlReleaseTableNamespaceColumn,
	)

	mock.
		ExpectQuery(query).
		WithArgs(key, namespace).
		WillReturnRows(
			mock.NewRows([]string{
				sqlReleaseTableBodyColumn,
			}).AddRow(
				body,
			),
		).RowsWillBeClosed()

	mockGetReleaseCustomLabels(mock, key, namespace, rel.Labels)

	got, err := sqlDriver.Get(key)
	require.NoError(t, err, "Failed to get release")

	assert.Equalf(t, rel, got, "Expected release {%v}, got {%v}", rel, got)
	assert.NoErrorf(t, mock.ExpectationsWereMet(), "sql expectations weren't met")
}

func TestSQLList(t *testing.T) {
	releases := []*rspb.Release{}
	releases = append(releases,
		releaseStub("key-1", 1, "default", common.StatusUninstalled),
		releaseStub("key-2", 1, "default", common.StatusUninstalled),
		releaseStub("key-3", 1, "default", common.StatusDeployed),
		releaseStub("key-4", 1, "default", common.StatusDeployed),
		releaseStub("key-5", 1, "default", common.StatusSuperseded),
		releaseStub("key-6", 1, "default", common.StatusSuperseded),
	)

	sqlDriver, mock := newTestFixtureSQL(t)

	for range 3 {
		query := fmt.Sprintf(
			"SELECT %s, %s, %s FROM %s WHERE %s = $1 AND %s = $2",
			sqlReleaseTableKeyColumn,
			sqlReleaseTableNamespaceColumn,
			sqlReleaseTableBodyColumn,
			sqlReleaseTableName,
			sqlReleaseTableOwnerColumn,
			sqlReleaseTableNamespaceColumn,
		)

		rows := mock.NewRows([]string{
			sqlReleaseTableKeyColumn,
			sqlReleaseTableNamespaceColumn,
			sqlReleaseTableBodyColumn,
		})
		labels := make(map[string]map[string]string, len(releases))
		keys := make([]string, 0, len(releases))
		for _, r := range releases {
			body, _ := encodeRelease(r)
			key := testKey(r.Name, r.Version)
			rows.AddRow(key, r.Namespace, body)
			keys = append(keys, key)
			labels[key] = r.Labels
		}
		mock.
			ExpectQuery(regexp.QuoteMeta(query)).
			WithArgs(sqlReleaseDefaultOwner, sqlDriver.namespace).
			WillReturnRows(rows).RowsWillBeClosed()

		mockGetReleaseCustomLabelsBatch(mock, keys, sqlDriver.namespace, labels)
	}

	// list all deleted releases
	del, err := sqlDriver.List(func(rel release.Releaser) bool {
		rls := convertReleaserToV1(t, rel)
		return rls.Info.Status == common.StatusUninstalled
	})
	// check
	require.NoError(t, err, "Failed to list deleted")
	assert.Len(t, del, 2, "Expected 2 deleted")

	// list all deployed releases
	dpl, err := sqlDriver.List(func(rel release.Releaser) bool {
		rls := convertReleaserToV1(t, rel)
		return rls.Info.Status == common.StatusDeployed
	})
	// check
	require.NoError(t, err, "Failed to list deployed")
	assert.Len(t, dpl, 2, "Expected 2 deployed")

	// list all superseded releases
	ssd, err := sqlDriver.List(func(rel release.Releaser) bool {
		rls := convertReleaserToV1(t, rel)
		return rls.Info.Status == common.StatusSuperseded
	})
	// check
	require.NoError(t, err, "Failed to list superseded")
	require.Len(t, ssd, 2, "Expected 2 superseded")
	require.NoErrorf(t, mock.ExpectationsWereMet(), "sql expectations weren't met")

	// Check if release having both system and custom labels, this is needed to ensure that selector filtering would work.
	rls := convertReleaserToV1(t, ssd[0])
	require.Contains(t, rls.Labels, "name", "Expected 'name' label in results, actual %v", rls.Labels)
	require.Contains(t, rls.Labels, "key1", "Expected 'key1' label in results, actual %v", rls.Labels)
}

// TestSQLListLoadsCustomLabelsInOneQuery makes sure List fetches the custom
// labels of all releases with a single query, and that the labels are still
// attached to the release they belong to.
func TestSQLListLoadsCustomLabelsInOneQuery(t *testing.T) {
	releases := []*rspb.Release{
		releaseStub("rls-a", 1, "default", common.StatusDeployed),
		releaseStub("rls-b", 1, "default", common.StatusDeployed),
		releaseStub("rls-c", 1, "default", common.StatusDeployed),
	}

	sqlDriver, mock := newTestFixtureSQL(t)

	rows := mock.NewRows([]string{
		sqlReleaseTableKeyColumn,
		sqlReleaseTableNamespaceColumn,
		sqlReleaseTableBodyColumn,
	})
	keys := make([]string, 0, len(releases))
	labels := make(map[string]map[string]string, len(releases))
	for i, r := range releases {
		// Give every release its own label, so labels returned in the wrong
		// order would make the test fail.
		r.Labels = map[string]string{"custom": fmt.Sprintf("value-%d", i)}
		body, _ := encodeRelease(r)
		key := testKey(r.Name, r.Version)
		rows.AddRow(key, r.Namespace, body)
		keys = append(keys, key)
		labels[key] = r.Labels
	}

	query := fmt.Sprintf(
		"SELECT %s, %s, %s FROM %s WHERE %s = $1 AND %s = $2",
		sqlReleaseTableKeyColumn,
		sqlReleaseTableNamespaceColumn,
		sqlReleaseTableBodyColumn,
		sqlReleaseTableName,
		sqlReleaseTableOwnerColumn,
		sqlReleaseTableNamespaceColumn,
	)
	mock.
		ExpectQuery(regexp.QuoteMeta(query)).
		WithArgs(sqlReleaseDefaultOwner, sqlDriver.namespace).
		WillReturnRows(rows).
		RowsWillBeClosed()

	mockGetReleaseCustomLabelsBatch(mock, keys, sqlDriver.namespace, labels)

	got, err := sqlDriver.List(func(release.Releaser) bool { return true })
	require.NoError(t, err)
	require.Len(t, got, len(releases))

	byName := make(map[string]*rspb.Release, len(got))
	for _, r := range got {
		rls := convertReleaserToV1(t, r)
		byName[rls.Name] = rls
	}
	for i, r := range releases {
		require.Contains(t, byName, r.Name)
		assert.Equal(t, fmt.Sprintf("value-%d", i), byName[r.Name].Labels["custom"])
		assert.Equal(t, r.Name, byName[r.Name].Labels["name"])
	}

	require.NoError(t, mock.ExpectationsWereMet())
}

// TestSQLListSkipsUndecodableRecordsBeforeLabelLookup makes sure a record that
// cannot be decoded is skipped before any labels are requested for it.
func TestSQLListSkipsUndecodableRecordsBeforeLabelLookup(t *testing.T) {
	valid := releaseStub("rls-a", 1, "default", common.StatusDeployed)

	sqlDriver, mock := newTestFixtureSQL(t)

	rows := mock.NewRows([]string{
		sqlReleaseTableKeyColumn,
		sqlReleaseTableNamespaceColumn,
		sqlReleaseTableBodyColumn,
	})
	rows.AddRow("broken.v1", valid.Namespace, "not-a-release")
	validBody, _ := encodeRelease(valid)
	validKey := testKey(valid.Name, valid.Version)
	rows.AddRow(validKey, valid.Namespace, validBody)

	query := fmt.Sprintf(
		"SELECT %s, %s, %s FROM %s WHERE %s = $1 AND %s = $2",
		sqlReleaseTableKeyColumn,
		sqlReleaseTableNamespaceColumn,
		sqlReleaseTableBodyColumn,
		sqlReleaseTableName,
		sqlReleaseTableOwnerColumn,
		sqlReleaseTableNamespaceColumn,
	)
	mock.
		ExpectQuery(regexp.QuoteMeta(query)).
		WithArgs(sqlReleaseDefaultOwner, sqlDriver.namespace).
		WillReturnRows(rows).
		RowsWillBeClosed()

	// The broken record must not be part of the labels lookup.
	mockGetReleaseCustomLabelsBatch(mock, []string{validKey}, sqlDriver.namespace, map[string]map[string]string{
		validKey: valid.Labels,
	})

	got, err := sqlDriver.List(func(release.Releaser) bool { return true })
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, valid.Name, convertReleaserToV1(t, got[0]).Name)

	require.NoError(t, mock.ExpectationsWereMet())
}

// TestSQLListDoesNotShareLabelMaps makes sure releases returned by List do not
// share the same labels map, which matters when the same release key exists in
// more than one namespace and the releases are listed across namespaces.
func TestSQLListDoesNotShareLabelMaps(t *testing.T) {
	first := releaseStub("rls-a", 1, "ns-a", common.StatusDeployed)
	second := releaseStub("rls-b", 1, "ns-b", common.StatusSuperseded)

	sqlDriver, mock := newTestFixtureSQL(t)
	// An empty driver namespace lists releases from all namespaces.
	sqlDriver.namespace = ""

	rows := mock.NewRows([]string{
		sqlReleaseTableKeyColumn,
		sqlReleaseTableNamespaceColumn,
		sqlReleaseTableBodyColumn,
	})
	for _, r := range []*rspb.Release{first, second} {
		body, _ := encodeRelease(r)
		rows.AddRow("shared.v1", r.Namespace, body)
	}

	query := fmt.Sprintf(
		"SELECT %s, %s, %s FROM %s WHERE %s = $1",
		sqlReleaseTableKeyColumn,
		sqlReleaseTableNamespaceColumn,
		sqlReleaseTableBodyColumn,
		sqlReleaseTableName,
		sqlReleaseTableOwnerColumn,
	)
	mock.
		ExpectQuery(regexp.QuoteMeta(query)).
		WithArgs(sqlReleaseDefaultOwner).
		WillReturnRows(rows).
		RowsWillBeClosed()

	// Custom labels are addressed by release key alone, so both releases with
	// the same key draw from the same bucket. That matches the driver
	// namespace filtering of getReleaseCustomLabels and is pinned here on
	// purpose.
	sharedLabels := map[string]string{"shared": "value"}
	mockGetReleaseCustomLabelsBatch(mock, []string{"shared.v1"}, "", map[string]map[string]string{
		"shared.v1": sharedLabels,
	})

	got, err := sqlDriver.List(func(release.Releaser) bool { return true })
	require.NoError(t, err)
	require.Len(t, got, 2)

	byName := make(map[string]map[string]string, len(got))
	for _, r := range got {
		rls := convertReleaserToV1(t, r)
		byName[rls.Name] = rls.Labels
	}

	assert.Equal(t, "rls-a", byName["rls-a"]["name"])
	assert.Equal(t, "deployed", byName["rls-a"]["status"])
	assert.Equal(t, "rls-b", byName["rls-b"]["name"])
	assert.Equal(t, "superseded", byName["rls-b"]["status"])
	// The custom labels are shared, but the maps are not: the system labels
	// above stay per release.
	assert.Equal(t, "value", byName["rls-a"]["shared"])
	assert.Equal(t, "value", byName["rls-b"]["shared"])

	require.NoError(t, mock.ExpectationsWereMet())
}

// TestSQLGetReleaseCustomLabelsBatchChunksKeys makes sure the batched lookup
// splits large sets of keys into statements with a bounded number of
// parameters.
func TestSQLGetReleaseCustomLabelsBatchChunksKeys(t *testing.T) {
	sqlDriver, mock := newTestFixtureSQL(t)

	total := sqlCustomLabelsBatchSize + 1
	records := make([]SQLReleaseWrapper, 0, total)
	keys := make([]string, 0, total)
	labels := make(map[string]map[string]string, total)
	for i := range total {
		key := fmt.Sprintf("release-%04d.v1", i)
		keys = append(keys, key)
		labels[key] = map[string]string{"custom": key}
		records = append(records, SQLReleaseWrapper{Key: key})
	}

	sorted := append([]string(nil), keys...)
	sort.Strings(sorted)
	mockGetReleaseCustomLabelsBatch(mock, sorted[:sqlCustomLabelsBatchSize], sqlDriver.namespace, labels)
	mockGetReleaseCustomLabelsBatch(mock, sorted[sqlCustomLabelsBatchSize:], sqlDriver.namespace, labels)

	got, err := sqlDriver.getReleaseCustomLabelsBatch(records)
	require.NoError(t, err)
	require.Len(t, got, total)
	for _, key := range keys {
		assert.Equal(t, map[string]string{"custom": key}, got[key])
	}

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSqlCreate(t *testing.T) {
	vers := 1
	name := "smug-pigeon"
	namespace := "default"
	key := testKey(name, vers)
	rel := releaseStub(name, vers, namespace, common.StatusDeployed)

	sqlDriver, mock := newTestFixtureSQL(t)
	body, _ := encodeRelease(rel)

	query := fmt.Sprintf(
		"INSERT INTO %s (%s,%s,%s,%s,%s,%s,%s,%s,%s) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)",
		sqlReleaseTableName,
		sqlReleaseTableKeyColumn,
		sqlReleaseTableTypeColumn,
		sqlReleaseTableBodyColumn,
		sqlReleaseTableNameColumn,
		sqlReleaseTableNamespaceColumn,
		sqlReleaseTableVersionColumn,
		sqlReleaseTableStatusColumn,
		sqlReleaseTableOwnerColumn,
		sqlReleaseTableCreatedAtColumn,
	)

	mock.ExpectBegin()
	mock.
		ExpectExec(regexp.QuoteMeta(query)).
		WithArgs(key, sqlReleaseDefaultType, body, rel.Name, rel.Namespace, int(rel.Version), rel.Info.Status.String(), sqlReleaseDefaultOwner, recentUnixTimestamp()).
		WillReturnResult(sqlmock.NewResult(1, 1))

	labelsQuery := fmt.Sprintf(
		"INSERT INTO %s (%s,%s,%s,%s) VALUES ($1,$2,$3,$4)",
		sqlCustomLabelsTableName,
		sqlCustomLabelsTableReleaseKeyColumn,
		sqlCustomLabelsTableReleaseNamespaceColumn,
		sqlCustomLabelsTableKeyColumn,
		sqlCustomLabelsTableValueColumn,
	)

	mock.MatchExpectationsInOrder(false)
	for k, v := range filterSystemLabels(rel.Labels) {
		mock.
			ExpectExec(regexp.QuoteMeta(labelsQuery)).
			WithArgs(key, rel.Namespace, k, v).
			WillReturnResult(sqlmock.NewResult(1, 1))
	}
	mock.ExpectCommit()

	require.NoErrorf(t, sqlDriver.Create(key, rel), "failed to create release with key %s", key)
	assert.NoErrorf(t, mock.ExpectationsWereMet(), "sql expectations weren't met")
}

func TestSqlCreateAlreadyExists(t *testing.T) {
	vers := 1
	name := "smug-pigeon"
	namespace := "default"
	key := testKey(name, vers)
	rel := releaseStub(name, vers, namespace, common.StatusDeployed)

	sqlDriver, mock := newTestFixtureSQL(t)
	body, _ := encodeRelease(rel)

	insertQuery := fmt.Sprintf(
		"INSERT INTO %s (%s,%s,%s,%s,%s,%s,%s,%s,%s) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)",
		sqlReleaseTableName,
		sqlReleaseTableKeyColumn,
		sqlReleaseTableTypeColumn,
		sqlReleaseTableBodyColumn,
		sqlReleaseTableNameColumn,
		sqlReleaseTableNamespaceColumn,
		sqlReleaseTableVersionColumn,
		sqlReleaseTableStatusColumn,
		sqlReleaseTableOwnerColumn,
		sqlReleaseTableCreatedAtColumn,
	)

	// Insert fails (primary key already exists)
	mock.ExpectBegin()
	mock.
		ExpectExec(regexp.QuoteMeta(insertQuery)).
		WithArgs(key, sqlReleaseDefaultType, body, rel.Name, rel.Namespace, int(rel.Version), rel.Info.Status.String(), sqlReleaseDefaultOwner, recentUnixTimestamp()).
		WillReturnError(errors.New("dialect dependent SQL error"))

	selectQuery := fmt.Sprintf(
		regexp.QuoteMeta("SELECT %s FROM %s WHERE %s = $1 AND %s = $2"),
		sqlReleaseTableKeyColumn,
		sqlReleaseTableName,
		sqlReleaseTableKeyColumn,
		sqlReleaseTableNamespaceColumn,
	)

	// Let's check that we do make sure the error is due to a release already existing
	mock.
		ExpectQuery(selectQuery).
		WithArgs(key, namespace).
		WillReturnRows(
			mock.NewRows([]string{
				sqlReleaseTableKeyColumn,
			}).AddRow(
				key,
			),
		).RowsWillBeClosed()
	mock.ExpectRollback()

	require.Errorf(t, sqlDriver.Create(key, rel), "failed to create release with key %s", key)
	assert.NoErrorf(t, mock.ExpectationsWereMet(), "sql expectations weren't met")
}

func TestSqlUpdate(t *testing.T) {
	execErr := errors.New("database unavailable")
	rowsErr := errors.New("rows affected unavailable")
	tests := []struct {
		name    string
		result  driver.Result
		execErr error
		wantErr error
	}{
		{"updated", sqlmock.NewResult(0, 1), nil, nil},
		{"missing", sqlmock.NewResult(0, 0), nil, ErrReleaseNotFound},
		{"execution error", nil, execErr, execErr},
		{"rows affected error", sqlmock.NewErrorResult(rowsErr), nil, rowsErr},
	}
	query := fmt.Sprintf(
		"UPDATE %s SET %s = $1, %s = $2, %s = $3, %s = $4, %s = $5, %s = $6, %s = $7 WHERE %s = $8 AND %s = $9",
		sqlReleaseTableName,
		sqlReleaseTableBodyColumn,
		sqlReleaseTableNameColumn,
		sqlReleaseTableVersionColumn,
		sqlReleaseTableStatusColumn,
		sqlReleaseTableOwnerColumn,
		sqlReleaseTableTypeColumn,
		sqlReleaseTableModifiedAtColumn,
		sqlReleaseTableKeyColumn,
		sqlReleaseTableNamespaceColumn,
	)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			name := "smug-pigeon"
			namespace := "default"
			key := testKey(name, 1)
			rel := releaseStub(name, 1, namespace, common.StatusDeployed)
			sqlDriver, mock := newTestFixtureSQL(t)
			body, err := encodeRelease(rel)
			require.NoError(t, err)

			expectation := mock.ExpectExec(regexp.QuoteMeta(query)).WithArgs(body, rel.Name, int(rel.Version), rel.Info.Status.String(), sqlReleaseDefaultOwner, sqlReleaseDefaultType, recentUnixTimestamp(), key, namespace)
			if tt.execErr != nil {
				expectation.WillReturnError(tt.execErr)
			} else {
				expectation.WillReturnResult(tt.result)
			}

			err = sqlDriver.Update(key, rel)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				if !errors.Is(tt.wantErr, ErrReleaseNotFound) {
					require.NotErrorIs(t, err, ErrReleaseNotFound)
				}
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestSqlQuery(t *testing.T) {
	// Reflect actual use cases in ../storage.go
	labelSetUnknown := map[string]string{
		"name":   "smug-pigeon",
		"owner":  sqlReleaseDefaultOwner,
		"status": "unknown",
	}
	labelSetDeployed := map[string]string{
		"name":   "smug-pigeon",
		"owner":  sqlReleaseDefaultOwner,
		"status": "deployed",
	}
	labelSetAll := map[string]string{
		"name":  "smug-pigeon",
		"owner": sqlReleaseDefaultOwner,
	}

	supersededRelease := releaseStub("smug-pigeon", 1, "default", common.StatusSuperseded)
	supersededReleaseBody, _ := encodeRelease(supersededRelease)
	deployedRelease := releaseStub("smug-pigeon", 2, "default", common.StatusDeployed)
	deployedReleaseBody, _ := encodeRelease(deployedRelease)

	// Let's actually start our test
	sqlDriver, mock := newTestFixtureSQL(t)

	query := fmt.Sprintf(
		"SELECT %s, %s, %s FROM %s WHERE %s = $1 AND %s = $2 AND %s = $3 AND %s = $4",
		sqlReleaseTableKeyColumn,
		sqlReleaseTableNamespaceColumn,
		sqlReleaseTableBodyColumn,
		sqlReleaseTableName,
		sqlReleaseTableNameColumn,
		sqlReleaseTableOwnerColumn,
		sqlReleaseTableStatusColumn,
		sqlReleaseTableNamespaceColumn,
	)

	mock.
		ExpectQuery(regexp.QuoteMeta(query)).
		WithArgs("smug-pigeon", sqlReleaseDefaultOwner, "unknown", "default").
		WillReturnRows(
			mock.NewRows([]string{
				sqlReleaseTableKeyColumn,
				sqlReleaseTableNamespaceColumn,
				sqlReleaseTableBodyColumn,
			}),
		).RowsWillBeClosed()

	deployedReleaseKey := testKey(deployedRelease.Name, deployedRelease.Version)
	mock.
		ExpectQuery(regexp.QuoteMeta(query)).
		WithArgs("smug-pigeon", sqlReleaseDefaultOwner, "deployed", "default").
		WillReturnRows(
			mock.NewRows([]string{
				sqlReleaseTableKeyColumn,
				sqlReleaseTableNamespaceColumn,
				sqlReleaseTableBodyColumn,
			}).AddRow(
				deployedReleaseKey,
				deployedRelease.Namespace,
				deployedReleaseBody,
			),
		).RowsWillBeClosed()

	mockGetReleaseCustomLabelsBatch(mock, []string{deployedReleaseKey}, sqlDriver.namespace, map[string]map[string]string{
		deployedReleaseKey: deployedRelease.Labels,
	})

	query = fmt.Sprintf(
		"SELECT %s, %s, %s FROM %s WHERE %s = $1 AND %s = $2 AND %s = $3",
		sqlReleaseTableKeyColumn,
		sqlReleaseTableNamespaceColumn,
		sqlReleaseTableBodyColumn,
		sqlReleaseTableName,
		sqlReleaseTableNameColumn,
		sqlReleaseTableOwnerColumn,
		sqlReleaseTableNamespaceColumn,
	)

	supersededReleaseKey := testKey(supersededRelease.Name, supersededRelease.Version)
	mock.
		ExpectQuery(regexp.QuoteMeta(query)).
		WithArgs("smug-pigeon", sqlReleaseDefaultOwner, "default").
		WillReturnRows(
			mock.NewRows([]string{
				sqlReleaseTableKeyColumn,
				sqlReleaseTableNamespaceColumn,
				sqlReleaseTableBodyColumn,
			}).AddRow(
				supersededReleaseKey,
				supersededRelease.Namespace,
				supersededReleaseBody,
			).AddRow(
				deployedReleaseKey,
				deployedRelease.Namespace,
				deployedReleaseBody,
			),
		).RowsWillBeClosed()

	mockGetReleaseCustomLabelsBatch(mock, []string{supersededReleaseKey, deployedReleaseKey}, sqlDriver.namespace, map[string]map[string]string{
		supersededReleaseKey: supersededRelease.Labels,
		deployedReleaseKey:   deployedRelease.Labels,
	})

	_, err := sqlDriver.Query(labelSetUnknown)
	require.Errorf(t, err, "Expected error {%v}, got nil", ErrReleaseNotFound)
	require.ErrorIsf(t, err, ErrReleaseNotFound, "failed to query for unknown smug-pigeon release")

	results, err := sqlDriver.Query(labelSetDeployed)
	require.NoError(t, err, "failed to query for deployed smug-pigeon release")

	for _, res := range results {
		assert.Equalf(t, res, deployedRelease, "Expected release {%v}, got {%v}", deployedRelease, res)
	}

	results, err = sqlDriver.Query(labelSetAll)
	require.NoError(t, err, "failed to query release history for smug-pigeon")
	assert.Len(t, results, 2, "expected a resultset of size 2")

	for _, res := range results {
		assert.False(t, !reflect.DeepEqual(res, deployedRelease) && !reflect.DeepEqual(res, supersededRelease), "Expected release {%v} or {%v}, got {%v}", deployedRelease, supersededRelease, res)
	}

	assert.NoErrorf(t, mock.ExpectationsWereMet(), "sql expectations weren't met")
}

func TestSqlDelete(t *testing.T) {
	vers := 1
	name := "smug-pigeon"
	namespace := "default"
	key := testKey(name, vers)
	rel := releaseStub(name, vers, namespace, common.StatusDeployed)

	body, _ := encodeRelease(rel)

	sqlDriver, mock := newTestFixtureSQL(t)

	selectQuery := fmt.Sprintf(
		"SELECT %s FROM %s WHERE %s = $1 AND %s = $2",
		sqlReleaseTableBodyColumn,
		sqlReleaseTableName,
		sqlReleaseTableKeyColumn,
		sqlReleaseTableNamespaceColumn,
	)

	mock.ExpectBegin()
	mock.
		ExpectQuery(regexp.QuoteMeta(selectQuery)).
		WithArgs(key, namespace).
		WillReturnRows(
			mock.NewRows([]string{
				sqlReleaseTableBodyColumn,
			}).AddRow(
				body,
			),
		).RowsWillBeClosed()

	deleteQuery := fmt.Sprintf(
		"DELETE FROM %s WHERE %s = $1 AND %s = $2",
		sqlReleaseTableName,
		sqlReleaseTableKeyColumn,
		sqlReleaseTableNamespaceColumn,
	)

	mock.
		ExpectExec(regexp.QuoteMeta(deleteQuery)).
		WithArgs(key, namespace).
		WillReturnResult(sqlmock.NewResult(0, 1))

	mockGetReleaseCustomLabels(mock, key, namespace, rel.Labels)

	deleteLabelsQuery := fmt.Sprintf(
		"DELETE FROM %s WHERE %s = $1 AND %s = $2",
		sqlCustomLabelsTableName,
		sqlCustomLabelsTableReleaseKeyColumn,
		sqlCustomLabelsTableReleaseNamespaceColumn,
	)
	mock.
		ExpectExec(regexp.QuoteMeta(deleteLabelsQuery)).
		WithArgs(key, namespace).
		WillReturnResult(sqlmock.NewResult(0, 1))

	mock.ExpectCommit()

	deletedRelease, err := sqlDriver.Delete(key)
	require.NoError(t, err)
	err = mock.ExpectationsWereMet()
	assert.NoErrorf(t, err, "sql expectations weren't met")
	require.NoError(t, err, "failed to delete release with key %q", key)

	assert.Equalf(t, rel, deletedRelease, "Expected release {%v}, got {%v}", rel, deletedRelease)
}

func mockGetReleaseCustomLabels(mock sqlmock.Sqlmock, key, namespace string, labels map[string]string) {
	query := fmt.Sprintf(
		regexp.QuoteMeta("SELECT %s, %s FROM %s WHERE %s = $1 AND %s = $2"),
		sqlCustomLabelsTableKeyColumn,
		sqlCustomLabelsTableValueColumn,
		sqlCustomLabelsTableName,
		sqlCustomLabelsTableReleaseKeyColumn,
		sqlCustomLabelsTableReleaseNamespaceColumn,
	)

	eq := mock.ExpectQuery(query).
		WithArgs(key, namespace)

	returnRows := mock.NewRows([]string{
		sqlCustomLabelsTableKeyColumn,
		sqlCustomLabelsTableValueColumn,
	})
	for k, v := range labels {
		returnRows.AddRow(k, v)
	}
	eq.WillReturnRows(returnRows).RowsWillBeClosed()
}

// mockGetReleaseCustomLabelsBatch expects a single custom labels query for all
// the given release keys. labels holds the labels of every key; it is written
// in the order of the sorted keys, matching getReleaseCustomLabelsBatch.
func mockGetReleaseCustomLabelsBatch(mock sqlmock.Sqlmock, keys []string, namespace string, labels map[string]map[string]string) {
	sorted := append([]string(nil), keys...)
	sort.Strings(sorted)

	placeholders := make([]string, len(sorted))
	args := make([]driver.Value, 0, len(sorted)+1)
	for i, key := range sorted {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		args = append(args, key)
	}
	args = append(args, namespace)

	query := fmt.Sprintf(
		"SELECT %s, %s, %s FROM %s WHERE %s IN (%s) AND %s = $%d",
		sqlCustomLabelsTableReleaseKeyColumn,
		sqlCustomLabelsTableKeyColumn,
		sqlCustomLabelsTableValueColumn,
		sqlCustomLabelsTableName,
		sqlCustomLabelsTableReleaseKeyColumn,
		strings.Join(placeholders, ","),
		sqlCustomLabelsTableReleaseNamespaceColumn,
		len(sorted)+1,
	)

	returnRows := mock.NewRows([]string{
		sqlCustomLabelsTableReleaseKeyColumn,
		sqlCustomLabelsTableKeyColumn,
		sqlCustomLabelsTableValueColumn,
	})
	for _, key := range sorted {
		labelKeys := make([]string, 0, len(labels[key]))
		for k := range labels[key] {
			labelKeys = append(labelKeys, k)
		}
		sort.Strings(labelKeys)
		for _, k := range labelKeys {
			returnRows.AddRow(key, k, labels[key][k])
		}
	}

	mock.
		ExpectQuery(regexp.QuoteMeta(query)).
		WithArgs(args...).
		WillReturnRows(returnRows).
		RowsWillBeClosed()
}

func TestSqlCheckAppliedMigrations(t *testing.T) {
	cases := []struct {
		migrationsToApply    []*migrate.Migration
		appliedMigrationsIDs []string
		expectedResult       bool
		errorExplanation     string
	}{
		{
			migrationsToApply:    []*migrate.Migration{{Id: "init1"}, {Id: "init2"}, {Id: "init3"}},
			appliedMigrationsIDs: []string{"1", "2", "init1", "3", "init2", "4", "5"},
			expectedResult:       false,
			errorExplanation:     "Has found one migration id \"init3\" as applied, that was not applied",
		},
		{
			migrationsToApply:    []*migrate.Migration{{Id: "init1"}, {Id: "init2"}, {Id: "init3"}},
			appliedMigrationsIDs: []string{"1", "2", "init1", "3", "init2", "4", "init3", "5"},
			expectedResult:       true,
			errorExplanation:     "Has not found one or more migration ids, that was applied",
		},
		{
			migrationsToApply:    []*migrate.Migration{{Id: "init"}},
			appliedMigrationsIDs: []string{"1", "2", "3", "inits", "4", "tinit", "5"},
			expectedResult:       false,
			errorExplanation:     "Has found single \"init\", that was not applied",
		},
		{
			migrationsToApply:    []*migrate.Migration{{Id: "init"}},
			appliedMigrationsIDs: []string{"1", "2", "init", "3", "init2", "4", "init3", "5"},
			expectedResult:       true,
			errorExplanation:     "Has not found single migration id \"init\", that was applied",
		},
	}
	for i, c := range cases {
		sqlDriver, mock := newTestFixtureSQL(t)
		rows := sqlmock.NewRows([]string{"id", "applied_at"})
		for _, id := range c.appliedMigrationsIDs {
			rows.AddRow(id, time.Time{})
		}
		mock.
			ExpectQuery("").
			WillReturnRows(rows)
		mock.ExpectCommit()
		assert.Equal(t, c.expectedResult, sqlDriver.checkAlreadyApplied(c.migrationsToApply), "Test case: %v, Expected: %v, Have: %v, Explanation: %v", i, c.expectedResult, !c.expectedResult, c.errorExplanation)
	}
}

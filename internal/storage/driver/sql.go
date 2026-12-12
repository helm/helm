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
	"fmt"
	"log/slog"
	"maps"
	"sort"
	"strconv"
	"time"

	"github.com/jmoiron/sqlx"
	migrate "github.com/rubenv/sql-migrate"

	sq "github.com/Masterminds/squirrel"

	// Import pq for postgres dialect
	_ "github.com/lib/pq"

	"helm.sh/helm/v4/internal/logging"
	rspb "helm.sh/helm/v4/internal/release/v2"
	"helm.sh/helm/v4/pkg/release"
)

var _ Driver = (*SQL)(nil)

var labelMap = map[string]struct{}{
	"modifiedAt": {},
	"createdAt":  {},
	"version":    {},
	"status":     {},
	"owner":      {},
	"name":       {},
}

const postgreSQLDialect = "postgres"

// SQLDriverName is the string name of this driver.
const SQLDriverName = "SQL"

const (
	sqlReleaseTableName      = "releases_v1"
	sqlCustomLabelsTableName = "custom_labels_v1"
)

// sqlCustomLabelsBatchSize is the maximum number of release keys bound to a
// single custom labels query. The SQL driver speaks Postgres, which allows
// 65535 parameters per statement; a smaller batch keeps individual statements
// and their argument slices predictable for large release histories.
const sqlCustomLabelsBatchSize = 500

const (
	sqlReleaseTableKeyColumn        = "key"
	sqlReleaseTableTypeColumn       = "type"
	sqlReleaseTableBodyColumn       = "body"
	sqlReleaseTableNameColumn       = "name"
	sqlReleaseTableNamespaceColumn  = "namespace"
	sqlReleaseTableVersionColumn    = "version"
	sqlReleaseTableStatusColumn     = "status"
	sqlReleaseTableOwnerColumn      = "owner"
	sqlReleaseTableCreatedAtColumn  = "createdAt"
	sqlReleaseTableModifiedAtColumn = "modifiedAt"

	sqlCustomLabelsTableReleaseKeyColumn       = "releaseKey"
	sqlCustomLabelsTableReleaseNamespaceColumn = "releaseNamespace"
	sqlCustomLabelsTableKeyColumn              = "key"
	sqlCustomLabelsTableValueColumn            = "value"
)

// Following limits based on k8s labels limits - https://kubernetes.io/docs/concepts/overview/working-with-objects/labels/#syntax-and-character-set
const (
	sqlCustomLabelsTableKeyMaxLength   = 253 + 1 + 63
	sqlCustomLabelsTableValueMaxLength = 63
)

const (
	sqlReleaseDefaultOwner = "helm"
	sqlReleaseDefaultType  = "helm.sh/release.v2"
)

// SQL is the sql storage driver implementation.
type SQL struct {
	db               *sqlx.DB
	namespace        string
	statementBuilder sq.StatementBuilderType
	// Embed a LogHolder to provide logger functionality
	logging.LogHolder
}

// Name returns the name of the driver.
func (s *SQL) Name() string {
	return SQLDriverName
}

// Check if all migrations al
func (s *SQL) checkAlreadyApplied(migrations []*migrate.Migration) bool {
	// make map (set) of ids for fast search
	migrationsIDs := make(map[string]struct{})
	for _, migration := range migrations {
		migrationsIDs[migration.Id] = struct{}{}
	}

	// get list of applied migrations
	migrate.SetDisableCreateTable(true)
	records, err := migrate.GetMigrationRecords(s.db.DB, postgreSQLDialect)
	migrate.SetDisableCreateTable(false)
	if err != nil {
		s.Logger().Debug("failed to get migration records", slog.Any("error", err))
		return false
	}

	for _, record := range records {
		if _, ok := migrationsIDs[record.Id]; ok {
			s.Logger().Debug("found previous migration", "id", record.Id, "appliedAt", record.AppliedAt)
			delete(migrationsIDs, record.Id)
		}
	}

	// check if all migrations applied
	if len(migrationsIDs) != 0 {
		for id := range migrationsIDs {
			s.Logger().Debug("find unapplied migration", "id", id)
		}
		return false
	}
	return true
}

func (s *SQL) ensureDBSetup() error {
	migrations := &migrate.MemoryMigrationSource{
		Migrations: []*migrate.Migration{
			{
				Id: "init",
				Up: []string{
					fmt.Sprintf(`
						CREATE TABLE %s (
							%s VARCHAR(90),
							%s VARCHAR(64) NOT NULL,
							%s TEXT NOT NULL,
							%s VARCHAR(64) NOT NULL,
							%s VARCHAR(64) NOT NULL,
							%s INTEGER NOT NULL,
							%s TEXT NOT NULL,
							%s TEXT NOT NULL,
							%s INTEGER NOT NULL,
							%s INTEGER NOT NULL DEFAULT 0,
							PRIMARY KEY(%s, %s)
						);
						CREATE INDEX ON %s (%s, %s);
						CREATE INDEX ON %s (%s);
						CREATE INDEX ON %s (%s);
						CREATE INDEX ON %s (%s);
						CREATE INDEX ON %s (%s);
						CREATE INDEX ON %s (%s);

						GRANT ALL ON %s TO PUBLIC;

						ALTER TABLE %s ENABLE ROW LEVEL SECURITY;
					`,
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
						sqlReleaseTableModifiedAtColumn,
						sqlReleaseTableKeyColumn,
						sqlReleaseTableNamespaceColumn,
						sqlReleaseTableName,
						sqlReleaseTableKeyColumn,
						sqlReleaseTableNamespaceColumn,
						sqlReleaseTableName,
						sqlReleaseTableVersionColumn,
						sqlReleaseTableName,
						sqlReleaseTableStatusColumn,
						sqlReleaseTableName,
						sqlReleaseTableOwnerColumn,
						sqlReleaseTableName,
						sqlReleaseTableCreatedAtColumn,
						sqlReleaseTableName,
						sqlReleaseTableModifiedAtColumn,
						sqlReleaseTableName,
						sqlReleaseTableName,
					),
				},
				Down: []string{
					fmt.Sprintf(`
						DROP TABLE %s;
					`, sqlReleaseTableName),
				},
			},
			{
				Id: "custom_labels",
				Up: []string{
					fmt.Sprintf(`
						CREATE TABLE %s (
							%s VARCHAR(64),
							%s VARCHAR(67),
							%s VARCHAR(%d),
							%s VARCHAR(%d)
						);
						CREATE INDEX ON %s (%s, %s);

						GRANT ALL ON %s TO PUBLIC;
						ALTER TABLE %s ENABLE ROW LEVEL SECURITY;
					`,
						sqlCustomLabelsTableName,
						sqlCustomLabelsTableReleaseKeyColumn,
						sqlCustomLabelsTableReleaseNamespaceColumn,
						sqlCustomLabelsTableKeyColumn,
						sqlCustomLabelsTableKeyMaxLength,
						sqlCustomLabelsTableValueColumn,
						sqlCustomLabelsTableValueMaxLength,
						sqlCustomLabelsTableName,
						sqlCustomLabelsTableReleaseKeyColumn,
						sqlCustomLabelsTableReleaseNamespaceColumn,
						sqlCustomLabelsTableName,
						sqlCustomLabelsTableName,
					),
				},
				Down: []string{
					fmt.Sprintf(`
						DELETE TABLE %s;
					`, sqlCustomLabelsTableName),
				},
			},
		},
	}

	// Check that init migration already applied
	if s.checkAlreadyApplied(migrations.Migrations) {
		return nil
	}

	// Populate the database with the relations we need if they don't exist yet
	_, err := migrate.Exec(s.db.DB, postgreSQLDialect, migrations, migrate.Up)
	return err
}

// SQLReleaseWrapper describes how Helm releases are stored in an SQL database
type SQLReleaseWrapper struct {
	// The primary key, made of {release-name}.{release-version}
	Key string `db:"key"`

	// See https://github.com/helm/helm/blob/c9fe3d118caec699eb2565df9838673af379ce12/pkg/storage/driver/secrets.go#L231
	Type string `db:"type"`

	// The rspb.Release body, as a base64-encoded string
	Body string `db:"body"`

	// Release "labels" that can be used as filters in the storage.Query(labels map[string]string)
	// we implemented. Note that allowing Helm users to filter against new dimensions will require a
	// new migration to be added, and the Create and/or update functions to be updated accordingly.
	Name       string `db:"name"`
	Namespace  string `db:"namespace"`
	Version    int    `db:"version"`
	Status     string `db:"status"`
	Owner      string `db:"owner"`
	CreatedAt  int    `db:"createdAt"`
	ModifiedAt int    `db:"modifiedAt"`
}

type SQLReleaseCustomLabelWrapper struct {
	ReleaseKey       string `db:"release_key"`
	ReleaseNamespace string `db:"release_namespace"`
	Key              string `db:"key"`
	Value            string `db:"value"`
}

// sqlReleaseCustomLabelsRow is a single custom label row, as read by
// getReleaseCustomLabelsBatch.
type sqlReleaseCustomLabelsRow struct {
	ReleaseKey string `db:"releaseKey"`
	Key        string `db:"key"`
	Value      string `db:"value"`
}

// NewSQL initializes a new sql driver.
func NewSQL(connectionString, namespace string) (*SQL, error) {
	db, err := sqlx.Connect(postgreSQLDialect, connectionString)
	if err != nil {
		return nil, err
	}

	driver := &SQL{
		db:               db,
		statementBuilder: sq.StatementBuilder.PlaceholderFormat(sq.Dollar),
	}

	if err := driver.ensureDBSetup(); err != nil {
		return nil, err
	}

	driver.namespace = namespace
	driver.SetLogger(slog.Default().Handler())

	return driver, nil
}

// Get returns the release named by key.
func (s *SQL) Get(key string) (release.Releaser, error) {
	var record SQLReleaseWrapper

	qb := s.statementBuilder.
		Select(sqlReleaseTableBodyColumn).
		From(sqlReleaseTableName).
		Where(sq.Eq{sqlReleaseTableKeyColumn: key}).
		Where(sq.Eq{sqlReleaseTableNamespaceColumn: s.namespace})

	query, args, err := qb.ToSql()
	if err != nil {
		s.Logger().Debug("failed to build query", slog.Any("error", err))
		return nil, err
	}

	// Get will return an error if the result is empty
	if err := s.db.Get(&record, query, args...); err != nil {
		s.Logger().Debug("got SQL error when getting release", slog.String("key", key), slog.Any("error", err))
		return nil, ErrReleaseNotFound
	}

	release, err := decodeRelease(record.Body)
	if err != nil {
		s.Logger().Debug("failed to decode data", slog.String("key", key), slog.Any("error", err))
		return nil, err
	}

	if release.Labels, err = s.getReleaseCustomLabels(key, s.namespace); err != nil {
		s.Logger().Debug(
			"failed to get release custom labels",
			slog.String("namespace", s.namespace),
			slog.String("key", key),
			slog.Any("error", err),
		)
		return nil, err
	}

	return release, nil
}

// List returns the list of all releases such that filter(release) == true
func (s *SQL) List(filter func(release.Releaser) bool) ([]release.Releaser, error) {
	sb := s.statementBuilder.
		Select(sqlReleaseTableKeyColumn, sqlReleaseTableNamespaceColumn, sqlReleaseTableBodyColumn).
		From(sqlReleaseTableName).
		Where(sq.Eq{sqlReleaseTableOwnerColumn: sqlReleaseDefaultOwner})

	// If a namespace was specified, we only list releases from that namespace
	if s.namespace != "" {
		sb = sb.Where(sq.Eq{sqlReleaseTableNamespaceColumn: s.namespace})
	}

	query, args, err := sb.ToSql()
	if err != nil {
		s.Logger().Debug("failed to build query", slog.Any("error", err))
		return nil, err
	}

	records := []SQLReleaseWrapper{}
	if err := s.db.Select(&records, query, args...); err != nil {
		s.Logger().Debug("failed to list", slog.Any("error", err))
		return nil, err
	}

	// Decode first, so that records that cannot be decoded are still skipped
	// without a labels lookup.
	decoded := make([]*rspb.Release, 0, len(records))
	decodedRecords := make([]SQLReleaseWrapper, 0, len(records))
	for _, record := range records {
		release, err := decodeRelease(record.Body)
		if err != nil {
			s.Logger().Debug("failed to decode release", slog.Any("record", record), slog.Any("error", err))
			continue
		}
		decoded = append(decoded, release)
		decodedRecords = append(decodedRecords, record)
	}

	customLabels, err := s.getReleaseCustomLabelsBatch(decodedRecords)
	if err != nil {
		s.Logger().Debug("failed to get release custom labels", slog.Any("error", err))
		return nil, err
	}

	var releases []release.Releaser
	for i, release := range decoded {
		labels := make(map[string]string, len(customLabels[decodedRecords[i].Key]))
		maps.Copy(labels, customLabels[decodedRecords[i].Key])
		maps.Copy(labels, getReleaseSystemLabels(release))
		release.Labels = labels

		if filter(release) {
			releases = append(releases, release)
		}
	}

	return releases, nil
}

// Query returns the set of releases that match the provided set of labels.
func (s *SQL) Query(labels map[string]string) ([]release.Releaser, error) {
	sb := s.statementBuilder.
		Select(sqlReleaseTableKeyColumn, sqlReleaseTableNamespaceColumn, sqlReleaseTableBodyColumn).
		From(sqlReleaseTableName)

	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		_, ok := labelMap[key]
		if !ok {
			s.Logger().Debug("unknown label", "key", key)
			return nil, fmt.Errorf("unknown label %s", key)
		}
		sb = sb.Where(sq.Eq{key: labels[key]})
	}

	// If a namespace was specified, we only list releases from that namespace
	if s.namespace != "" {
		sb = sb.Where(sq.Eq{sqlReleaseTableNamespaceColumn: s.namespace})
	}

	// Build our query
	query, args, err := sb.ToSql()
	if err != nil {
		s.Logger().Debug("failed to build query", slog.Any("error", err))
		return nil, err
	}

	records := []SQLReleaseWrapper{}
	if err := s.db.Select(&records, query, args...); err != nil {
		s.Logger().Debug("failed to query with labels", slog.Any("error", err))
		return nil, err
	}

	if len(records) == 0 {
		return nil, ErrReleaseNotFound
	}

	// Decode first, so that records that cannot be decoded are still skipped
	// without a labels lookup.
	decoded := make([]*rspb.Release, 0, len(records))
	decodedRecords := make([]SQLReleaseWrapper, 0, len(records))
	for _, record := range records {
		release, err := decodeRelease(record.Body)
		if err != nil {
			s.Logger().Debug("failed to decode release", slog.Any("record", record), slog.Any("error", err))
			continue
		}
		decoded = append(decoded, release)
		decodedRecords = append(decodedRecords, record)
	}

	customLabels, err := s.getReleaseCustomLabelsBatch(decodedRecords)
	if err != nil {
		s.Logger().Debug("failed to get release custom labels", slog.Any("error", err))
		return nil, err
	}

	var releases []release.Releaser
	for i, release := range decoded {
		labels := make(map[string]string, len(customLabels[decodedRecords[i].Key]))
		maps.Copy(labels, customLabels[decodedRecords[i].Key])
		release.Labels = labels

		releases = append(releases, release)
	}

	if len(releases) == 0 {
		return nil, ErrReleaseNotFound
	}

	return releases, nil
}

// Create creates a new release.
func (s *SQL) Create(key string, rel release.Releaser) error {
	rls, err := releaserToV1Release(rel)
	if err != nil {
		return err
	}

	namespace := rls.Namespace
	if namespace == "" {
		namespace = defaultNamespace
	}
	s.namespace = namespace

	body, err := encodeRelease(rls)
	if err != nil {
		s.Logger().Debug("failed to encode release", slog.Any("error", err))
		return err
	}

	transaction, err := s.db.Beginx()
	if err != nil {
		s.Logger().Debug("failed to start SQL transaction", slog.Any("error", err))
		return fmt.Errorf("error beginning transaction: %w", err)
	}

	insertQuery, args, err := s.statementBuilder.
		Insert(sqlReleaseTableName).
		Columns(
			sqlReleaseTableKeyColumn,
			sqlReleaseTableTypeColumn,
			sqlReleaseTableBodyColumn,
			sqlReleaseTableNameColumn,
			sqlReleaseTableNamespaceColumn,
			sqlReleaseTableVersionColumn,
			sqlReleaseTableStatusColumn,
			sqlReleaseTableOwnerColumn,
			sqlReleaseTableCreatedAtColumn,
		).
		Values(
			key,
			sqlReleaseDefaultType,
			body,
			rls.Name,
			namespace,
			int(rls.Version),
			rls.Info.Status.String(),
			sqlReleaseDefaultOwner,
			int(time.Now().Unix()),
		).ToSql()
	if err != nil {
		s.Logger().Debug("failed to build insert query", slog.Any("error", err))
		return err
	}

	if _, err := transaction.Exec(insertQuery, args...); err != nil {
		defer transaction.Rollback()

		selectQuery, args, buildErr := s.statementBuilder.
			Select(sqlReleaseTableKeyColumn).
			From(sqlReleaseTableName).
			Where(sq.Eq{sqlReleaseTableKeyColumn: key}).
			Where(sq.Eq{sqlReleaseTableNamespaceColumn: s.namespace}).
			ToSql()
		if buildErr != nil {
			s.Logger().Debug("failed to build select query", "error", buildErr)
			return err
		}

		var record SQLReleaseWrapper
		if err := transaction.Get(&record, selectQuery, args...); err == nil {
			s.Logger().Debug("release already exists", slog.String("key", key))
			return ErrReleaseExists
		}

		s.Logger().Debug("failed to store release in SQL database", slog.String("key", key), slog.Any("error", err))
		return err
	}

	// Filtering labels before insert cause in SQL storage driver system releases are stored in separate columns of release table
	for k, v := range filterSystemLabels(rls.Labels) {
		insertLabelsQuery, args, err := s.statementBuilder.
			Insert(sqlCustomLabelsTableName).
			Columns(
				sqlCustomLabelsTableReleaseKeyColumn,
				sqlCustomLabelsTableReleaseNamespaceColumn,
				sqlCustomLabelsTableKeyColumn,
				sqlCustomLabelsTableValueColumn,
			).
			Values(
				key,
				namespace,
				k,
				v,
			).ToSql()
		if err != nil {
			defer transaction.Rollback()
			s.Logger().Debug("failed to build insert query", slog.Any("error", err))
			return err
		}

		if _, err := transaction.Exec(insertLabelsQuery, args...); err != nil {
			defer transaction.Rollback()
			s.Logger().Debug("failed to write Labels", slog.Any("error", err))
			return err
		}
	}
	defer transaction.Commit()

	return nil
}

// Update updates a release.
//
// Custom labels on an existing revision are meant to be preserved. A release's
// labels are set by Create, and a revision keeps the labels it was created with
// once it is superseded, rather than picking up the labels of the upgrade that
// superseded it. TestUpgradeRelease_Labels in pkg/action is what asserts this.
//
// The drivers arrive at that from opposite directions. Here labels live in a
// separate table written only by Create, so an update leaves them untouched. The
// configmaps, memory and secrets drivers instead store labels on the record
// itself and replace the record wholesale on update, so they have to re-apply
// the labels every time or the update would discard all of them. A side effect
// is that those drivers persist a label change where this driver silently would
// not. No caller changes labels between Create and Update, so the two agree in
// practice.
func (s *SQL) Update(key string, rel release.Releaser) error {
	rls, err := releaserToV1Release(rel)
	if err != nil {
		return err
	}
	namespace := rls.Namespace
	if namespace == "" {
		namespace = defaultNamespace
	}
	s.namespace = namespace

	body, err := encodeRelease(rls)
	if err != nil {
		s.Logger().Debug("failed to encode release", slog.Any("error", err))
		return err
	}

	query, args, err := s.statementBuilder.
		Update(sqlReleaseTableName).
		Set(sqlReleaseTableBodyColumn, body).
		Set(sqlReleaseTableNameColumn, rls.Name).
		Set(sqlReleaseTableVersionColumn, int(rls.Version)).
		Set(sqlReleaseTableStatusColumn, rls.Info.Status.String()).
		Set(sqlReleaseTableOwnerColumn, sqlReleaseDefaultOwner).
		Set(sqlReleaseTableTypeColumn, sqlReleaseDefaultType).
		Set(sqlReleaseTableModifiedAtColumn, int(time.Now().Unix())).
		Where(sq.Eq{sqlReleaseTableKeyColumn: key}).
		Where(sq.Eq{sqlReleaseTableNamespaceColumn: namespace}).
		ToSql()
	if err != nil {
		s.Logger().Debug("failed to build update query", slog.Any("error", err))
		return err
	}

	result, err := s.db.Exec(query, args...)
	if err != nil {
		s.Logger().Debug("failed to update release in SQL database", slog.String("key", key), slog.Any("error", err))
		return err
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrReleaseNotFound
	}

	return nil
}

// Delete deletes a release or returns ErrReleaseNotFound.
func (s *SQL) Delete(key string) (release.Releaser, error) {
	transaction, err := s.db.Beginx()
	if err != nil {
		s.Logger().Debug("failed to start SQL transaction", slog.Any("error", err))
		return nil, fmt.Errorf("error beginning transaction: %w", err)
	}

	selectQuery, args, err := s.statementBuilder.
		Select(sqlReleaseTableBodyColumn).
		From(sqlReleaseTableName).
		Where(sq.Eq{sqlReleaseTableKeyColumn: key}).
		Where(sq.Eq{sqlReleaseTableNamespaceColumn: s.namespace}).
		ToSql()
	if err != nil {
		s.Logger().Debug("failed to build select query", slog.Any("error", err))
		return nil, err
	}

	var record SQLReleaseWrapper
	err = transaction.Get(&record, selectQuery, args...)
	if err != nil {
		s.Logger().Debug("release not found", slog.String("key", key), slog.Any("error", err))
		return nil, ErrReleaseNotFound
	}

	release, err := decodeRelease(record.Body)
	if err != nil {
		s.Logger().Debug("failed to decode release", slog.String("key", key), slog.Any("error", err))
		transaction.Rollback()
		return nil, err
	}
	defer transaction.Commit()

	deleteQuery, args, err := s.statementBuilder.
		Delete(sqlReleaseTableName).
		Where(sq.Eq{sqlReleaseTableKeyColumn: key}).
		Where(sq.Eq{sqlReleaseTableNamespaceColumn: s.namespace}).
		ToSql()
	if err != nil {
		s.Logger().Debug("failed to build delete query", slog.Any("error", err))
		return nil, err
	}

	_, err = transaction.Exec(deleteQuery, args...)
	if err != nil {
		s.Logger().Debug("failed perform delete query", slog.Any("error", err))
		return release, err
	}

	if release.Labels, err = s.getReleaseCustomLabels(key, s.namespace); err != nil {
		s.Logger().Debug(
			"failed to get release custom labels",
			slog.String("namespace", s.namespace),
			slog.String("key", key),
			slog.Any("error", err))
		return nil, err
	}

	deleteCustomLabelsQuery, args, err := s.statementBuilder.
		Delete(sqlCustomLabelsTableName).
		Where(sq.Eq{sqlCustomLabelsTableReleaseKeyColumn: key}).
		Where(sq.Eq{sqlCustomLabelsTableReleaseNamespaceColumn: s.namespace}).
		ToSql()
	if err != nil {
		s.Logger().Debug("failed to build delete Labels query", slog.Any("error", err))
		return nil, err
	}
	_, err = transaction.Exec(deleteCustomLabelsQuery, args...)
	return release, err
}

// Get release custom labels from database
func (s *SQL) getReleaseCustomLabels(key, _ string) (map[string]string, error) {
	query, args, err := s.statementBuilder.
		Select(sqlCustomLabelsTableKeyColumn, sqlCustomLabelsTableValueColumn).
		From(sqlCustomLabelsTableName).
		Where(sq.Eq{
			sqlCustomLabelsTableReleaseKeyColumn:       key,
			sqlCustomLabelsTableReleaseNamespaceColumn: s.namespace,
		}).
		ToSql()
	if err != nil {
		return nil, err
	}

	labelsList := []SQLReleaseCustomLabelWrapper{}
	if err := s.db.Select(&labelsList, query, args...); err != nil {
		return nil, err
	}

	labelsMap := make(map[string]string)
	for _, i := range labelsList {
		labelsMap[i.Key] = i.Value
	}

	return filterSystemLabels(labelsMap), nil
}

// getReleaseCustomLabelsBatch loads the custom labels of the given releases
// with one query per batch of release keys, instead of one query per release.
//
// The labels are keyed by release key. Releases without labels are present in
// the result with an empty, non-nil map.
func (s *SQL) getReleaseCustomLabelsBatch(records []SQLReleaseWrapper) (map[string]map[string]string, error) {
	keys := make([]string, 0, len(records))
	seen := make(map[string]struct{}, len(records))
	for _, record := range records {
		if _, ok := seen[record.Key]; ok {
			continue
		}
		seen[record.Key] = struct{}{}
		keys = append(keys, record.Key)
	}
	// Keep the generated statements stable, which also keeps them easy to
	// assert on in tests.
	sort.Strings(keys)

	rawLabels := make(map[string]map[string]string, len(keys))
	for _, key := range keys {
		rawLabels[key] = make(map[string]string)
	}

	for start := 0; start < len(keys); start += sqlCustomLabelsBatchSize {
		end := min(start+sqlCustomLabelsBatchSize, len(keys))

		query, args, err := s.statementBuilder.
			Select(
				sqlCustomLabelsTableReleaseKeyColumn,
				sqlCustomLabelsTableKeyColumn,
				sqlCustomLabelsTableValueColumn,
			).
			From(sqlCustomLabelsTableName).
			Where(sq.Eq{
				sqlCustomLabelsTableReleaseKeyColumn:       keys[start:end],
				sqlCustomLabelsTableReleaseNamespaceColumn: s.namespace,
			}).
			ToSql()
		if err != nil {
			return nil, err
		}

		rows := []sqlReleaseCustomLabelsRow{}
		if err := s.db.Select(&rows, query, args...); err != nil {
			return nil, err
		}

		for _, row := range rows {
			labels, ok := rawLabels[row.ReleaseKey]
			if !ok {
				labels = make(map[string]string)
				rawLabels[row.ReleaseKey] = labels
			}
			labels[row.Key] = row.Value
		}
	}

	labelsByKey := make(map[string]map[string]string, len(rawLabels))
	for key, labels := range rawLabels {
		labelsByKey[key] = filterSystemLabels(labels)
	}

	return labelsByKey, nil
}

// Rebuild system labels from release object
func getReleaseSystemLabels(rls *rspb.Release) map[string]string {
	return map[string]string{
		"name":    rls.Name,
		"owner":   sqlReleaseDefaultOwner,
		"status":  rls.Info.Status.String(),
		"version": strconv.Itoa(rls.Version),
	}
}

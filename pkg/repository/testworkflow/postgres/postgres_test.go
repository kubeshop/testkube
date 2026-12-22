package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/database/postgres/sqlc"
	"github.com/kubeshop/testkube/pkg/repository/sequence"
	"github.com/kubeshop/testkube/pkg/repository/testworkflow"
)

// Mock implementations
type MockTestWorkflowExecutionQueriesInterface struct {
	mock.Mock
}

func (m *MockTestWorkflowExecutionQueriesInterface) WithTx(tx pgx.Tx) sqlc.TestWorkflowExecutionQueriesInterface {
	args := m.Called(tx)
	return args.Get(0).(sqlc.TestWorkflowExecutionQueriesInterface)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetTestWorkflowExecution(ctx context.Context, arg sqlc.GetTestWorkflowExecutionParams) (sqlc.GetTestWorkflowExecutionRow, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).(sqlc.GetTestWorkflowExecutionRow), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetTestWorkflowExecutionByNameAndTestWorkflow(ctx context.Context, arg sqlc.GetTestWorkflowExecutionByNameAndTestWorkflowParams) (sqlc.GetTestWorkflowExecutionByNameAndTestWorkflowRow, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).(sqlc.GetTestWorkflowExecutionByNameAndTestWorkflowRow), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetTestWorkflowExecutionWithRunner(ctx context.Context, arg sqlc.GetTestWorkflowExecutionWithRunnerParams) (sqlc.GetTestWorkflowExecutionWithRunnerRow, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).(sqlc.GetTestWorkflowExecutionWithRunnerRow), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetLatestTestWorkflowExecutionByTestWorkflow(ctx context.Context, arg sqlc.GetLatestTestWorkflowExecutionByTestWorkflowParams) (sqlc.GetLatestTestWorkflowExecutionByTestWorkflowRow, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).(sqlc.GetLatestTestWorkflowExecutionByTestWorkflowRow), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetLatestTestWorkflowExecutionsByTestWorkflows(ctx context.Context, arg sqlc.GetLatestTestWorkflowExecutionsByTestWorkflowsParams) ([]sqlc.GetLatestTestWorkflowExecutionsByTestWorkflowsRow, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).([]sqlc.GetLatestTestWorkflowExecutionsByTestWorkflowsRow), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetRunningTestWorkflowExecutions(ctx context.Context, arg sqlc.GetRunningTestWorkflowExecutionsParams) ([]sqlc.GetRunningTestWorkflowExecutionsRow, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).([]sqlc.GetRunningTestWorkflowExecutionsRow), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetFinishedTestWorkflowExecutions(ctx context.Context, arg sqlc.GetFinishedTestWorkflowExecutionsParams) ([]sqlc.GetFinishedTestWorkflowExecutionsRow, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).([]sqlc.GetFinishedTestWorkflowExecutionsRow), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetFinishedTestWorkflowExecutionsByWorkflow(ctx context.Context, arg sqlc.GetFinishedTestWorkflowExecutionsByWorkflowParams) ([]sqlc.GetFinishedTestWorkflowExecutionsByWorkflowRow, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).([]sqlc.GetFinishedTestWorkflowExecutionsByWorkflowRow), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetTestWorkflowExecutionsTotals(ctx context.Context, arg sqlc.GetTestWorkflowExecutionsTotalsParams) ([]sqlc.GetTestWorkflowExecutionsTotalsRow, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).([]sqlc.GetTestWorkflowExecutionsTotalsRow), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetTestWorkflowExecutionsTotalsByWorkflow(ctx context.Context, arg sqlc.GetTestWorkflowExecutionsTotalsByWorkflowParams) ([]sqlc.GetTestWorkflowExecutionsTotalsByWorkflowRow, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).([]sqlc.GetTestWorkflowExecutionsTotalsByWorkflowRow), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetTestWorkflowExecutions(ctx context.Context, arg sqlc.GetTestWorkflowExecutionsParams) ([]sqlc.GetTestWorkflowExecutionsRow, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).([]sqlc.GetTestWorkflowExecutionsRow), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetTestWorkflowExecutionsSummary(ctx context.Context, arg sqlc.GetTestWorkflowExecutionsSummaryParams) ([]sqlc.GetTestWorkflowExecutionsSummaryRow, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).([]sqlc.GetTestWorkflowExecutionsSummaryRow), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetTestWorkflowExecutionsSummaryByWorkflow(ctx context.Context, arg sqlc.GetTestWorkflowExecutionsSummaryByWorkflowParams) ([]sqlc.GetTestWorkflowExecutionsSummaryByWorkflowRow, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).([]sqlc.GetTestWorkflowExecutionsSummaryByWorkflowRow), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) CountTestWorkflowExecutions(ctx context.Context, arg sqlc.CountTestWorkflowExecutionsParams) (int64, error) {
	args := m.Called(ctx, arg)
	return int64(args.Int(0)), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) InsertTestWorkflowExecution(ctx context.Context, arg sqlc.InsertTestWorkflowExecutionParams) error {
	args := m.Called(ctx, arg)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) InsertTestWorkflowSignature(ctx context.Context, arg sqlc.InsertTestWorkflowSignatureParams) (pgtype.UUID, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).(pgtype.UUID), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) InsertTestWorkflowResult(ctx context.Context, arg sqlc.InsertTestWorkflowResultParams) error {
	args := m.Called(ctx, arg)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) InsertTestWorkflowOutput(ctx context.Context, arg sqlc.InsertTestWorkflowOutputParams) error {
	args := m.Called(ctx, arg)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) InsertTestWorkflowReport(ctx context.Context, arg sqlc.InsertTestWorkflowReportParams) error {
	args := m.Called(ctx, arg)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) UpsertTestWorkflowResourceAggregations(ctx context.Context, arg sqlc.UpsertTestWorkflowResourceAggregationsParams) error {
	args := m.Called(ctx, arg)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) InsertTestWorkflow(ctx context.Context, arg sqlc.InsertTestWorkflowParams) error {
	args := m.Called(ctx, arg)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetMaxReportOrder(ctx context.Context, executionID string) (int32, error) {
	args := m.Called(ctx, executionID)
	return args.Get(0).(int32), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) UpdateTestWorkflowExecution(ctx context.Context, arg sqlc.UpdateTestWorkflowExecutionParams) error {
	args := m.Called(ctx, arg)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) UpdateTestWorkflowExecutionResult(ctx context.Context, arg sqlc.UpdateTestWorkflowExecutionResultParams) error {
	args := m.Called(ctx, arg)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) UpdateTestWorkflowExecutionResultStrict(ctx context.Context, arg sqlc.UpdateTestWorkflowExecutionResultStrictParams) (string, error) {
	args := m.Called(ctx, arg)
	return args.String(0), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) FinishTestWorkflowExecutionResultStrict(ctx context.Context, arg sqlc.FinishTestWorkflowExecutionResultStrictParams) (string, error) {
	args := m.Called(ctx, arg)
	return args.String(0), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) UpdateExecutionStatusAt(ctx context.Context, arg sqlc.UpdateExecutionStatusAtParams) error {
	args := m.Called(ctx, arg)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) UpdateExecutionStatusAtStrict(ctx context.Context, arg sqlc.UpdateExecutionStatusAtStrictParams) error {
	args := m.Called(ctx, arg)
	return args.Error(0)
}
func (m *MockTestWorkflowExecutionQueriesInterface) UpdateExecutionStatus(ctx context.Context, arg sqlc.UpdateExecutionStatusParams) error {
	args := m.Called(ctx, arg)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) DeleteTestWorkflowOutputs(ctx context.Context, executionID string) error {
	args := m.Called(ctx, executionID)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) DeleteTestWorkflowExecutionsByTestWorkflow(ctx context.Context, arg sqlc.DeleteTestWorkflowExecutionsByTestWorkflowParams) error {
	args := m.Called(ctx, arg)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) DeleteAllTestWorkflowExecutions(ctx context.Context, arg sqlc.DeleteAllTestWorkflowExecutionsParams) error {
	args := m.Called(ctx, arg)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) DeleteTestWorkflowExecutionsByTestWorkflows(ctx context.Context, arg sqlc.DeleteTestWorkflowExecutionsByTestWorkflowsParams) error {
	args := m.Called(ctx, arg)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetTestWorkflowMetrics(ctx context.Context, arg sqlc.GetTestWorkflowMetricsParams) ([]sqlc.GetTestWorkflowMetricsRow, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).([]sqlc.GetTestWorkflowMetricsRow), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetPreviousFinishedState(ctx context.Context, arg sqlc.GetPreviousFinishedStateParams) (pgtype.Text, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).(pgtype.Text), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetTestWorkflowExecutionTags(ctx context.Context, arg sqlc.GetTestWorkflowExecutionTagsParams) ([]sqlc.GetTestWorkflowExecutionTagsRow, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).([]sqlc.GetTestWorkflowExecutionTagsRow), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) InitTestWorkflowExecution(ctx context.Context, arg sqlc.InitTestWorkflowExecutionParams) error {
	args := m.Called(ctx, arg)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) AssignTestWorkflowExecution(ctx context.Context, arg sqlc.AssignTestWorkflowExecutionParams) (string, error) {
	args := m.Called(ctx, arg)
	return args.String(0), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) GetUnassignedTestWorkflowExecutions(ctx context.Context, arg sqlc.GetUnassignedTestWorkflowExecutionsParams) ([]sqlc.GetUnassignedTestWorkflowExecutionsRow, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).([]sqlc.GetUnassignedTestWorkflowExecutionsRow), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) AbortTestWorkflowExecutionIfQueued(ctx context.Context, arg sqlc.AbortTestWorkflowExecutionIfQueuedParams) (string, error) {
	args := m.Called(ctx, arg)
	return args.String(0), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) AbortTestWorkflowResultIfQueued(ctx context.Context, arg sqlc.AbortTestWorkflowResultIfQueuedParams) error {
	args := m.Called(ctx, arg)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) DeleteTestWorkflowSignatures(ctx context.Context, executionID string) error {
	args := m.Called(ctx, executionID)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) DeleteTestWorkflowResult(ctx context.Context, executionID string) error {
	args := m.Called(ctx, executionID)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) DeleteTestWorkflowReports(ctx context.Context, executionID string) error {
	args := m.Called(ctx, executionID)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) DeleteTestWorkflowResourceAggregations(ctx context.Context, executionID string) error {
	args := m.Called(ctx, executionID)
	return args.Error(0)
}

func (m *MockTestWorkflowExecutionQueriesInterface) UpdateTestWorkflowExecutionTags(ctx context.Context, arg sqlc.UpdateTestWorkflowExecutionTagsParams) (int64, error) {
	args := m.Called(ctx, arg)
	return args.Get(0).(int64), args.Error(1)
}

func (m *MockTestWorkflowExecutionQueriesInterface) DeleteTestWorkflow(ctx context.Context, arg sqlc.DeleteTestWorkflowParams) error {
	args := m.Called(ctx, arg)
	return args.Error(0)
}

// Mock DatabaseInterface
type MockDatabaseInterface struct {
	mock.Mock
}

func (m *MockDatabaseInterface) Begin(ctx context.Context) (pgx.Tx, error) {
	args := m.Called(ctx)
	return args.Get(0).(pgx.Tx), args.Error(1)
}

// Mock Tx
type MockTx struct {
	mock.Mock
}

// Begin mocks the Begin method
func (m *MockTx) Begin(ctx context.Context) (pgx.Tx, error) {
	args := m.Called(ctx)
	return args.Get(0).(pgx.Tx), args.Error(1)
}

// Commit mocks the Commit method
func (m *MockTx) Commit(ctx context.Context) error {
	args := m.Called(ctx)
	return args.Error(0)
}

// Rollback mocks the Rollback method
func (m *MockTx) Rollback(ctx context.Context) error {
	args := m.Called(ctx)
	return args.Error(0)
}

// CopyFrom mocks the CopyFrom method
func (m *MockTx) CopyFrom(ctx context.Context, tableName pgx.Identifier, columnNames []string, rowSrc pgx.CopyFromSource) (int64, error) {
	args := m.Called(ctx, tableName, columnNames, rowSrc)
	return args.Get(0).(int64), args.Error(1)
}

// SendBatch mocks the SendBatch method
func (m *MockTx) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults {
	args := m.Called(ctx, b)
	return args.Get(0).(pgx.BatchResults)
}

// LargeObjects mocks the LargeObjects method
func (m *MockTx) LargeObjects() pgx.LargeObjects {
	args := m.Called()
	return args.Get(0).(pgx.LargeObjects)
}

// Prepare mocks the Prepare method
func (m *MockTx) Prepare(ctx context.Context, name, sql string) (*pgconn.StatementDescription, error) {
	args := m.Called(ctx, name, sql)
	return args.Get(0).(*pgconn.StatementDescription), args.Error(1)
}

// Exec mocks the Exec method
func (m *MockTx) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	args := m.Called(ctx, sql, arguments)
	return args.Get(0).(pgconn.CommandTag), args.Error(1)
}

// Query mocks the Query method
func (m *MockTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	callArgs := m.Called(ctx, sql, args)
	return callArgs.Get(0).(pgx.Rows), callArgs.Error(1)
}

// QueryRow mocks the QueryRow method
func (m *MockTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	callArgs := m.Called(ctx, sql, args)
	return callArgs.Get(0).(pgx.Row)
}

// Conn mocks the Conn method
func (m *MockTx) Conn() *pgx.Conn {
	args := m.Called()
	return args.Get(0).(*pgx.Conn)
}

// Mock SequenceRepository
type MockSequenceRepository struct {
	mock.Mock
}

func (m *MockSequenceRepository) GetNextExecutionNumber(ctx context.Context, name string, executionType sequence.ExecutionType) (int32, error) {
	args := m.Called(ctx, name, executionType)
	return int32(args.Int(0)), args.Error(1)
}

func (m *MockSequenceRepository) DeleteExecutionNumber(ctx context.Context, name string, executionType sequence.ExecutionType) error {
	args := m.Called(ctx, name, executionType)
	return args.Error(0)
}

func (m *MockSequenceRepository) DeleteAllExecutionNumbers(ctx context.Context, executionType sequence.ExecutionType) error {
	args := m.Called(ctx, executionType)
	return args.Error(0)
}

func (m *MockSequenceRepository) DeleteExecutionNumbers(ctx context.Context, names []string, executionType sequence.ExecutionType) error {
	args := m.Called(ctx, names, executionType)
	return args.Error(0)
}

// Mock Filter
type MockFilter struct {
	mock.Mock
}

func (m *MockFilter) Name() string {
	return m.Called().String(0)
}

func (m *MockFilter) NameDefined() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) Names() []string {
	return m.Called().Get(0).([]string)
}

func (m *MockFilter) NamesDefined() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) LastNDays() int {
	return m.Called().Int(0)
}

func (m *MockFilter) LastNDaysDefined() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) StartDate() time.Time {
	return m.Called().Get(0).(time.Time)
}

func (m *MockFilter) StartDateDefined() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) EndDate() time.Time {
	return m.Called().Get(0).(time.Time)
}

func (m *MockFilter) EndDateDefined() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) Statuses() []testkube.TestWorkflowStatus {
	return m.Called().Get(0).([]testkube.TestWorkflowStatus)
}

func (m *MockFilter) StatusesDefined() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) StatusDetailsTypes() []string {
	return m.Called().Get(0).([]string)
}

func (m *MockFilter) StatusDetailsTypesDefined() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) Page() int {
	return m.Called().Int(0)
}

func (m *MockFilter) PageSize() int {
	return m.Called().Int(0)
}

func (m *MockFilter) Skip() int {
	return m.Called().Int(0)
}

func (m *MockFilter) SkipDefined() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) TextSearch() string {
	return m.Called().String(0)
}

func (m *MockFilter) TextSearchDefined() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) Selector() string {
	return m.Called().String(0)
}

func (m *MockFilter) TagSelector() string {
	return m.Called().String(0)
}

func (m *MockFilter) LabelSelector() *testworkflow.LabelSelector {
	return m.Called().Get(0).(*testworkflow.LabelSelector)
}

func (m *MockFilter) ActorName() string {
	return m.Called().String(0)
}

func (m *MockFilter) MinDurationMs() int64 {
	return m.Called().Get(0).(int64)
}

func (m *MockFilter) MaxDurationMs() int64 {
	return m.Called().Get(0).(int64)
}

func (m *MockFilter) DurationDefined() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) ActorNameDefined() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) ActorType() testkube.TestWorkflowRunningContextActorType {
	return m.Called().Get(0).(testkube.TestWorkflowRunningContextActorType)
}

func (m *MockFilter) ActorTypeDefined() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) GroupID() string {
	return m.Called().String(0)
}

func (m *MockFilter) GroupIDDefined() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) RunnerID() string {
	return m.Called().String(0)
}

func (m *MockFilter) RunnerIDDefined() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) Initialized() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) InitializedDefined() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) Assigned() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) AssignedDefined() bool {
	return m.Called().Bool(0)
}

func (m *MockFilter) HealthRanges() [][2]float64 {
	return m.Called().Get(0).([][2]float64)
}

func (m *MockFilter) HealthRangesDefined() bool {
	return m.Called().Bool(0)
}

// Helper functions for tests
func createTestExecution() *testkube.TestWorkflowExecution {
	status := testkube.PASSED_TestWorkflowStatus
	return &testkube.TestWorkflowExecution{
		Id:          "test-id",
		Name:        "test-execution",
		GroupId:     "group-1",
		RunnerId:    "runner-1",
		Namespace:   "default",
		Number:      1,
		ScheduledAt: time.Now(),
		StatusAt:    time.Now(),
		Result: &testkube.TestWorkflowResult{
			Status: &status,
		},
		Workflow: &testkube.TestWorkflow{
			Name:      "test-workflow",
			Namespace: "default",
			Spec:      &testkube.TestWorkflowSpec{},
		},
		Tags: map[string]string{
			"env": "test",
		},
	}
}

func createTestFilter() *MockFilter {
	filter := &MockFilter{}
	filter.On("Page").Return(0)
	filter.On("PageSize").Return(100)
	filter.On("NameDefined").Return(false)
	filter.On("NamesDefined").Return(false)
	filter.On("TextSearchDefined").Return(false)
	filter.On("StartDateDefined").Return(false)
	filter.On("EndDateDefined").Return(false)
	filter.On("LastNDaysDefined").Return(false)
	filter.On("StatusesDefined").Return(false)
	filter.On("StatusDetailsTypesDefined").Return(false)
	filter.On("RunnerIDDefined").Return(false)
	filter.On("AssignedDefined").Return(false)
	filter.On("ActorNameDefined").Return(false)
	filter.On("ActorTypeDefined").Return(false)
	filter.On("DurationDefined").Return(false)
	filter.On("GroupIDDefined").Return(false)
	filter.On("InitializedDefined").Return(false)
	filter.On("HealthRangesDefined").Return(false)
	filter.On("Selector").Return("")
	filter.On("TagSelector").Return("")
	filter.On("LabelSelector").Return((*testworkflow.LabelSelector)(nil))
	filter.On("SkipDefined").Return(false)
	return filter
}

func createTestRow() sqlc.GetTestWorkflowExecutionRow {
	tagsJSON, _ := json.Marshal(map[string]string{"env": "test"})
	return sqlc.GetTestWorkflowExecutionRow{
		ID:                  "test-id",
		GroupID:             pgtype.Text{String: "group-1", Valid: true},
		RunnerID:            pgtype.Text{String: "runner-1", Valid: true},
		Name:                "test-execution",
		Namespace:           pgtype.Text{String: "default", Valid: true},
		Number:              pgtype.Int4{Int32: 1, Valid: true},
		ScheduledAt:         pgtype.Timestamptz{Time: time.Now(), Valid: true},
		StatusAt:            pgtype.Timestamptz{Time: time.Now(), Valid: true},
		DisableWebhooks:     pgtype.Bool{Bool: false, Valid: true},
		Tags:                tagsJSON,
		RunningContext:      []byte(`{}`),
		ConfigParams:        []byte(`{}`),
		Runtime:             []byte(`{}`),
		Status:              pgtype.Text{String: "passed", Valid: true},
		PredictedStatus:     pgtype.Text{String: "passed", Valid: true},
		QueuedAt:            pgtype.Timestamptz{Time: time.Now(), Valid: true},
		StartedAt:           pgtype.Timestamptz{Time: time.Now(), Valid: true},
		FinishedAt:          pgtype.Timestamptz{Time: time.Now(), Valid: true},
		Duration:            pgtype.Text{String: "5m", Valid: true},
		TotalDuration:       pgtype.Text{String: "5m", Valid: true},
		DurationMs:          pgtype.Int4{Int32: 300000, Valid: true},
		PausedMs:            pgtype.Int4{Int32: 0, Valid: true},
		TotalDurationMs:     pgtype.Int4{Int32: 300000, Valid: true},
		Pauses:              []byte(`[]`),
		Initialization:      []byte(`{}`),
		Steps:               []byte(`{}`),
		WorkflowName:        pgtype.Text{String: "test-workflow", Valid: true},
		WorkflowNamespace:   pgtype.Text{String: "default", Valid: true},
		WorkflowDescription: pgtype.Text{String: "Test workflow", Valid: true},
		WorkflowLabels:      []byte(`{}`),
		WorkflowAnnotations: []byte(`{}`),
		WorkflowCreated:     pgtype.Timestamptz{Time: time.Now(), Valid: true},
		WorkflowUpdated:     pgtype.Timestamptz{Time: time.Now(), Valid: true},
		WorkflowSpec:        []byte(`{}`),
		WorkflowReadOnly:    pgtype.Bool{Bool: false, Valid: true},
		WorkflowStatus:      []byte(`{}`),
		SignaturesJson:      []byte(`[]`),
		OutputsJson:         []byte(`[]`),
		ReportsJson:         []byte(`[]`),
	}
}

// Unit Tests

func TestPostgresRepository_Get(t *testing.T) {
	mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
	mockDB := &MockDatabaseInterface{}

	repo := &PostgresRepository{
		db:             mockDB,
		queries:        mockQueries,
		organizationID: "org-id",
		environmentID:  "env-id",
	}

	t.Run("Success", func(t *testing.T) {
		ctx := context.Background()
		executionID := "test-id"

		row := createTestRow()
		mockQueries.On("GetTestWorkflowExecution", ctx, sqlc.GetTestWorkflowExecutionParams{ID: executionID, OrganizationID: "org-id", EnvironmentID: "env-id"}).Return(row, nil)

		result, err := repo.Get(ctx, executionID)

		assert.NoError(t, err)
		assert.Equal(t, executionID, result.Id)
		assert.Equal(t, "test-execution", result.Name)
		mockQueries.AssertExpectations(t)
	})

	t.Run("NotFound", func(t *testing.T) {
		ctx := context.Background()
		executionID := "not-found"

		mockQueries.On("GetTestWorkflowExecution", ctx, sqlc.GetTestWorkflowExecutionParams{ID: executionID, OrganizationID: "org-id", EnvironmentID: "env-id"}).Return(sqlc.GetTestWorkflowExecutionRow{}, pgx.ErrNoRows)

		_, err := repo.Get(ctx, executionID)

		assert.Error(t, err)
		assert.Contains(t, err.Error(), pgx.ErrNoRows.Error())
		mockQueries.AssertExpectations(t)
	})
}

func TestPostgresRepository_GetByNameAndTestWorkflow(t *testing.T) {
	mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
	repo := &PostgresRepository{queries: mockQueries}

	t.Run("Success", func(t *testing.T) {
		ctx := context.Background()
		name := "test-execution"
		workflowName := "test-workflow"

		row := sqlc.GetTestWorkflowExecutionByNameAndTestWorkflowRow(createTestRow())
		params := sqlc.GetTestWorkflowExecutionByNameAndTestWorkflowParams{
			Name:         name,
			WorkflowName: workflowName,
		}

		mockQueries.On("GetTestWorkflowExecutionByNameAndTestWorkflow", ctx, params).Return(row, nil)

		result, err := repo.GetByNameAndTestWorkflow(ctx, name, workflowName)

		assert.NoError(t, err)
		assert.Equal(t, "test-id", result.Id)
		assert.Equal(t, name, result.Name)
		mockQueries.AssertExpectations(t)
	})

	t.Run("NotFound", func(t *testing.T) {
		ctx := context.Background()
		name := "not-found"
		workflowName := "test-workflow"

		params := sqlc.GetTestWorkflowExecutionByNameAndTestWorkflowParams{
			Name:         name,
			WorkflowName: workflowName,
		}

		mockQueries.On("GetTestWorkflowExecutionByNameAndTestWorkflow", ctx, params).Return(sqlc.GetTestWorkflowExecutionByNameAndTestWorkflowRow{}, pgx.ErrNoRows)

		_, err := repo.GetByNameAndTestWorkflow(ctx, name, workflowName)

		assert.Error(t, err)
		assert.Contains(t, err.Error(), pgx.ErrNoRows.Error())
		mockQueries.AssertExpectations(t)
	})
}

func TestPostgresRepository_GetLatestByTestWorkflow(t *testing.T) {
	mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
	repo := &PostgresRepository{queries: mockQueries}

	t.Run("Success", func(t *testing.T) {
		ctx := context.Background()
		workflowName := "test-workflow"
		sortByNumber := true

		params := sqlc.GetLatestTestWorkflowExecutionByTestWorkflowParams{
			WorkflowName: workflowName,
			SortByNumber: sortByNumber,
		}

		row := sqlc.GetLatestTestWorkflowExecutionByTestWorkflowRow(createTestRow())
		mockQueries.On("GetLatestTestWorkflowExecutionByTestWorkflow", ctx, params).Return(row, nil)

		result, err := repo.GetLatestByTestWorkflow(ctx, workflowName, testworkflow.LatestSortByNumber)

		assert.NoError(t, err)
		assert.NotNil(t, result)
		assert.Equal(t, "test-id", result.Id)
		mockQueries.AssertExpectations(t)
	})

	t.Run("NotFound", func(t *testing.T) {
		ctx := context.Background()
		workflowName := "not-found"
		sortByNumber := true

		params := sqlc.GetLatestTestWorkflowExecutionByTestWorkflowParams{
			WorkflowName: workflowName,
			SortByNumber: sortByNumber,
		}

		mockQueries.On("GetLatestTestWorkflowExecutionByTestWorkflow", ctx, params).Return(sqlc.GetLatestTestWorkflowExecutionByTestWorkflowRow{}, pgx.ErrNoRows)

		result, err := repo.GetLatestByTestWorkflow(ctx, workflowName, testworkflow.LatestSortByNumber)

		assert.Error(t, err)
		assert.Nil(t, result)
		mockQueries.AssertExpectations(t)
	})
}

func TestPostgresRepository_GetLatestByTestWorkflows(t *testing.T) {
	mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
	repo := &PostgresRepository{queries: mockQueries, organizationID: "org-id", environmentID: "env-id"}

	t.Run("Success", func(t *testing.T) {
		ctx := context.Background()
		workflowNames := []string{"workflow1", "workflow2"}

		rows := []sqlc.GetLatestTestWorkflowExecutionsByTestWorkflowsRow{
			sqlc.GetLatestTestWorkflowExecutionsByTestWorkflowsRow(createTestRow()),
		}

		mockQueries.On("GetLatestTestWorkflowExecutionsByTestWorkflows", ctx, sqlc.GetLatestTestWorkflowExecutionsByTestWorkflowsParams{WorkflowNames: workflowNames, OrganizationID: "org-id", EnvironmentID: "env-id"}).Return(rows, nil)

		result, err := repo.GetLatestByTestWorkflows(ctx, workflowNames)

		assert.NoError(t, err)
		assert.Len(t, result, 1)
		mockQueries.AssertExpectations(t)
	})

	t.Run("EmptyInput", func(t *testing.T) {
		ctx := context.Background()
		workflowNames := []string{}

		result, err := repo.GetLatestByTestWorkflows(ctx, workflowNames)

		assert.NoError(t, err)
		assert.Nil(t, result)
	})
}

func TestPostgresRepository_GetRunning(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		repo := &PostgresRepository{queries: mockQueries, organizationID: "org-id", environmentID: "env-id"}
		ctx := context.Background()

		row := createTestRow()
		row.Status = pgtype.Text{String: "running", Valid: true}
		rows := []sqlc.GetRunningTestWorkflowExecutionsRow{
			sqlc.GetRunningTestWorkflowExecutionsRow(row),
		}

		mockQueries.On("GetRunningTestWorkflowExecutions", ctx, sqlc.GetRunningTestWorkflowExecutionsParams{OrganizationID: "org-id", EnvironmentID: "env-id"}).Return(rows, nil)

		result, err := repo.GetRunning(ctx)

		assert.NoError(t, err)
		assert.Len(t, result, 1)
		assert.Equal(t, "test-id", result[0].Id)
		mockQueries.AssertExpectations(t)
	})

	t.Run("Error", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		repo := &PostgresRepository{queries: mockQueries, organizationID: "org-id", environmentID: "env-id"}
		ctx := context.Background()

		mockQueries.On("GetRunningTestWorkflowExecutions", ctx, sqlc.GetRunningTestWorkflowExecutionsParams{OrganizationID: "org-id", EnvironmentID: "env-id"}).Return([]sqlc.GetRunningTestWorkflowExecutionsRow{}, errors.New("database error"))

		result, err := repo.GetRunning(ctx)

		assert.Error(t, err)
		assert.Nil(t, result)
		mockQueries.AssertExpectations(t)
	})
}

func TestPostgresRepository_GetExecutionsTotals(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		mockDB := &MockDatabaseInterface{}
		mockTx := &MockTx{}
		repo := &PostgresRepository{db: mockDB, queries: mockQueries}

		ctx := context.Background()
		filter := createTestFilter()

		rows := []sqlc.GetTestWorkflowExecutionsTotalsRow{
			{
				Status: pgtype.Text{String: string(testkube.PASSED_TestWorkflowStatus), Valid: true},
				Count:  5,
			},
			{
				Status: pgtype.Text{String: string(testkube.FAILED_TestWorkflowStatus), Valid: true},
				Count:  3,
			},
		}

		expectForceCustomPlanTx(mockDB, mockTx, mockQueries, ctx)
		mockQueries.On("GetTestWorkflowExecutionsTotals", ctx, mock.AnythingOfType("sqlc.GetTestWorkflowExecutionsTotalsParams")).Return(rows, nil)

		result, err := repo.GetExecutionsTotals(ctx, filter)

		assert.NoError(t, err)
		assert.Equal(t, int32(5), result.Passed)
		assert.Equal(t, int32(3), result.Failed)
		assert.Equal(t, int32(8), result.Results)
		mockQueries.AssertExpectations(t)
		mockDB.AssertExpectations(t)
		mockTx.AssertExpectations(t)
	})
}

// expectForceCustomPlanTx wires a MockTx so that withForceCustomPlan can run
// successfully: Begin -> Exec(SET LOCAL ...) -> WithTx -> Commit/Rollback.
func expectForceCustomPlanTx(mockDB *MockDatabaseInterface, mockTx *MockTx, mockQueries *MockTestWorkflowExecutionQueriesInterface, ctx context.Context) {
	mockDB.On("Begin", ctx).Return(mockTx, nil)
	mockTx.On("Exec", ctx, "SET LOCAL plan_cache_mode = force_custom_plan", mock.Anything).
		Return(pgconn.CommandTag{}, nil)
	mockTx.On("Commit", ctx).Return(nil)
	mockTx.On("Rollback", ctx).Return(nil)
	mockQueries.On("WithTx", mockTx).Return(mockQueries)
}

func TestPostgresRepository_GetExecutionsTotals_NameOnlyFastPath(t *testing.T) {
	t.Run("RoutesToByWorkflowQuery", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		repo := &PostgresRepository{
			queries:        mockQueries,
			organizationID: "org-1",
			environmentID:  "env-1",
		}
		ctx := context.Background()
		filter := testworkflow.NewExecutionsFilter().WithName("my-workflow")

		expectedParams := sqlc.GetTestWorkflowExecutionsTotalsByWorkflowParams{
			OrganizationID: "org-1",
			EnvironmentID:  "env-1",
			WorkflowName:   pgtype.Text{String: "my-workflow", Valid: true},
		}
		rows := []sqlc.GetTestWorkflowExecutionsTotalsByWorkflowRow{
			{Status: pgtype.Text{String: string(testkube.PASSED_TestWorkflowStatus), Valid: true}, Count: 7},
			{Status: pgtype.Text{String: string(testkube.FAILED_TestWorkflowStatus), Valid: true}, Count: 2},
			{Status: pgtype.Text{String: string(testkube.RUNNING_TestWorkflowStatus), Valid: true}, Count: 1},
			{Status: pgtype.Text{String: string(testkube.QUEUED_TestWorkflowStatus), Valid: true}, Count: 4},
		}

		mockQueries.On("GetTestWorkflowExecutionsTotalsByWorkflow", ctx, expectedParams).Return(rows, nil)

		result, err := repo.GetExecutionsTotals(ctx, filter)

		assert.NoError(t, err)
		assert.Equal(t, int32(7), result.Passed)
		assert.Equal(t, int32(2), result.Failed)
		assert.Equal(t, int32(1), result.Running)
		assert.Equal(t, int32(4), result.Queued)
		assert.Equal(t, int32(14), result.Results)
		mockQueries.AssertExpectations(t)
		mockQueries.AssertNotCalled(t, "GetTestWorkflowExecutionsTotals")
	})

	t.Run("FallsBackWhenExtraFilterPresent", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		mockDB := &MockDatabaseInterface{}
		mockTx := &MockTx{}
		repo := &PostgresRepository{
			db:             mockDB,
			queries:        mockQueries,
			organizationID: "org-1",
			environmentID:  "env-1",
		}
		ctx := context.Background()
		filter := testworkflow.NewExecutionsFilter().
			WithName("my-workflow").
			WithStatus(string(testkube.PASSED_TestWorkflowStatus))

		expectForceCustomPlanTx(mockDB, mockTx, mockQueries, ctx)
		mockQueries.On("GetTestWorkflowExecutionsTotals", ctx, mock.AnythingOfType("sqlc.GetTestWorkflowExecutionsTotalsParams")).
			Return([]sqlc.GetTestWorkflowExecutionsTotalsRow{}, nil)

		_, err := repo.GetExecutionsTotals(ctx, filter)

		assert.NoError(t, err)
		mockQueries.AssertExpectations(t)
		mockQueries.AssertNotCalled(t, "GetTestWorkflowExecutionsTotalsByWorkflow")
	})

	t.Run("FallsBackWhenNoFilter", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		mockDB := &MockDatabaseInterface{}
		mockTx := &MockTx{}
		repo := &PostgresRepository{
			db:             mockDB,
			queries:        mockQueries,
			organizationID: "org-1",
			environmentID:  "env-1",
		}
		ctx := context.Background()

		expectForceCustomPlanTx(mockDB, mockTx, mockQueries, ctx)
		mockQueries.On("GetTestWorkflowExecutionsTotals", ctx, mock.AnythingOfType("sqlc.GetTestWorkflowExecutionsTotalsParams")).
			Return([]sqlc.GetTestWorkflowExecutionsTotalsRow{}, nil)

		_, err := repo.GetExecutionsTotals(ctx)

		assert.NoError(t, err)
		mockQueries.AssertExpectations(t)
		mockQueries.AssertNotCalled(t, "GetTestWorkflowExecutionsTotalsByWorkflow")
	})
}

func TestPostgresRepository_GetExecutionsSummary_NameOnlyFastPath(t *testing.T) {
	t.Run("RoutesToByWorkflowQuery", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		repo := &PostgresRepository{
			queries:        mockQueries,
			organizationID: "org-1",
			environmentID:  "env-1",
		}
		ctx := context.Background()
		filter := testworkflow.NewExecutionsFilter().WithName("my-workflow")
		// NewExecutionsFilter defaults to PageSize = PageDefaultLimit (100), Page = 0.
		expectedParams := sqlc.GetTestWorkflowExecutionsSummaryByWorkflowParams{
			OrganizationID: "org-1",
			EnvironmentID:  "env-1",
			WorkflowName:   pgtype.Text{String: "my-workflow", Valid: true},
			Fst:            int32(filter.Page() * filter.PageSize()),
			Lmt:            int32(filter.PageSize()),
		}
		rows := []sqlc.GetTestWorkflowExecutionsSummaryByWorkflowRow{
			sqlc.GetTestWorkflowExecutionsSummaryByWorkflowRow(createTestRow()),
		}

		mockQueries.On("GetTestWorkflowExecutionsSummaryByWorkflow", ctx, expectedParams).Return(rows, nil)

		result, err := repo.GetExecutionsSummary(ctx, filter)

		assert.NoError(t, err)
		assert.Len(t, result, 1)
		mockQueries.AssertExpectations(t)
		mockQueries.AssertNotCalled(t, "GetTestWorkflowExecutionsSummary")
	})

	t.Run("FallsBackWhenExtraFilterPresent", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		mockDB := &MockDatabaseInterface{}
		mockTx := &MockTx{}
		repo := &PostgresRepository{
			db:             mockDB,
			queries:        mockQueries,
			organizationID: "org-1",
			environmentID:  "env-1",
		}
		ctx := context.Background()
		filter := createTestFilter() // NameDefined = false → falls back

		expectForceCustomPlanTx(mockDB, mockTx, mockQueries, ctx)
		mockQueries.On("GetTestWorkflowExecutionsSummary", ctx, mock.AnythingOfType("sqlc.GetTestWorkflowExecutionsSummaryParams")).
			Return([]sqlc.GetTestWorkflowExecutionsSummaryRow{}, nil)

		_, err := repo.GetExecutionsSummary(ctx, filter)

		assert.NoError(t, err)
		mockQueries.AssertExpectations(t)
		mockQueries.AssertNotCalled(t, "GetTestWorkflowExecutionsSummaryByWorkflow")
	})
}

func TestIsNameOnlyFilter(t *testing.T) {
	t.Run("TrueForNameOnly", func(t *testing.T) {
		f := testworkflow.NewExecutionsFilter().WithName("my-workflow")
		assert.True(t, isNameOnlyFilter(f))
	})

	t.Run("FalseForNil", func(t *testing.T) {
		assert.False(t, isNameOnlyFilter(nil))
	})

	t.Run("FalseWhenNameNotSet", func(t *testing.T) {
		f := testworkflow.NewExecutionsFilter()
		assert.False(t, isNameOnlyFilter(f))
	})

	t.Run("FalseWhenStatusAlsoSet", func(t *testing.T) {
		f := testworkflow.NewExecutionsFilter().
			WithName("my-workflow").
			WithStatus(string(testkube.PASSED_TestWorkflowStatus))
		assert.False(t, isNameOnlyFilter(f))
	})

	t.Run("FalseWhenTextSearchAlsoSet", func(t *testing.T) {
		f := testworkflow.NewExecutionsFilter().
			WithName("my-workflow").
			WithTextSearch("foo")
		assert.False(t, isNameOnlyFilter(f))
	})

	t.Run("FalseWhenSelectorAlsoSet", func(t *testing.T) {
		f := testworkflow.NewExecutionsFilter().
			WithName("my-workflow").
			WithSelector("env=prod")
		assert.False(t, isNameOnlyFilter(f))
	})
}

func TestPostgresRepository_GetExecutions(t *testing.T) {
	mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
	mockDB := &MockDatabaseInterface{}
	mockTx := &MockTx{}
	repo := &PostgresRepository{db: mockDB, queries: mockQueries}

	t.Run("Success", func(t *testing.T) {
		ctx := context.Background()
		filter := createTestFilter()

		rows := []sqlc.GetTestWorkflowExecutionsRow{
			sqlc.GetTestWorkflowExecutionsRow(createTestRow()),
		}

		expectForceCustomPlanTx(mockDB, mockTx, mockQueries, ctx)
		mockQueries.On("GetTestWorkflowExecutions", ctx, mock.AnythingOfType("sqlc.GetTestWorkflowExecutionsParams")).Return(rows, nil)

		result, err := repo.GetExecutions(ctx, filter)

		assert.NoError(t, err)
		assert.Len(t, result, 1)
		mockQueries.AssertExpectations(t)
	})
}

func TestPostgresRepository_Insert(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		mockDB := &MockDatabaseInterface{}
		mockTx := &MockTx{}
		repo := &PostgresRepository{
			db:      mockDB,
			queries: mockQueries,
		}

		ctx := context.Background()
		execution := createTestExecution()

		// Mock transaction
		mockDB.On("Begin", ctx).Return(mockTx, nil)
		mockTx.On("Rollback", ctx).Return(nil)
		mockTx.On("Commit", ctx).Return(nil)
		mockQueries.On("WithTx", mockTx).Return(mockQueries)

		// Mock insert operations
		mockQueries.On("InsertTestWorkflowExecution", ctx, mock.AnythingOfType("sqlc.InsertTestWorkflowExecutionParams")).Return(nil)
		mockQueries.On("InsertTestWorkflowResult", ctx, mock.AnythingOfType("sqlc.InsertTestWorkflowResultParams")).Return(nil)
		mockQueries.On("InsertTestWorkflow", ctx, mock.AnythingOfType("sqlc.InsertTestWorkflowParams")).Return(nil)

		err := repo.Insert(ctx, *execution)

		assert.NoError(t, err)
		mockQueries.AssertExpectations(t)
		mockDB.AssertExpectations(t)
		mockTx.AssertExpectations(t)
	})

	t.Run("TransactionError", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		mockDB := &MockDatabaseInterface{}
		mockTx := &MockTx{}
		repo := &PostgresRepository{
			db:      mockDB,
			queries: mockQueries,
		}

		ctx := context.Background()
		execution := createTestExecution()

		mockDB.On("Begin", ctx).Return(mockTx, errors.New("transaction error"))

		err := repo.Insert(ctx, *execution)

		assert.Error(t, err)
		assert.Contains(t, err.Error(), "transaction error")
		mockDB.AssertExpectations(t)
	})
}

func TestPostgresRepository_UpdateResult(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		repo := &PostgresRepository{queries: mockQueries}
		ctx := context.Background()
		id := "test-id"
		result := &testkube.TestWorkflowResult{
			Status:     &[]testkube.TestWorkflowStatus{testkube.PASSED_TestWorkflowStatus}[0],
			FinishedAt: time.Now(),
		}

		mockQueries.On("UpdateTestWorkflowExecutionResult", ctx, mock.AnythingOfType("sqlc.UpdateTestWorkflowExecutionResultParams")).Return(nil)
		mockQueries.On("UpdateExecutionStatusAt", ctx, mock.AnythingOfType("sqlc.UpdateExecutionStatusAtParams")).Return(nil)

		err := repo.UpdateResult(ctx, id, result)

		assert.NoError(t, err)
		mockQueries.AssertExpectations(t)
	})

	t.Run("UpdateError", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		repo := &PostgresRepository{queries: mockQueries}
		ctx := context.Background()
		id := "test-id"
		result := &testkube.TestWorkflowResult{
			Status: &[]testkube.TestWorkflowStatus{testkube.PASSED_TestWorkflowStatus}[0],
		}

		mockQueries.On("UpdateTestWorkflowExecutionResult", ctx, mock.AnythingOfType("sqlc.UpdateTestWorkflowExecutionResultParams")).Return(errors.New("update error"))

		err := repo.UpdateResult(ctx, id, result)

		assert.Error(t, err)
		assert.Contains(t, err.Error(), "update error")
		mockQueries.AssertExpectations(t)
	})
}

func TestPostgresRepository_UpdateTags(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		repo := &PostgresRepository{
			queries:        mockQueries,
			organizationID: "org-1",
			environmentID:  "env-1",
		}
		ctx := context.Background()
		id := "test-id"
		tags := map[string]string{"env": "prod", "team": "qa"}

		mockQueries.On("UpdateTestWorkflowExecutionTags", ctx, mock.AnythingOfType("sqlc.UpdateTestWorkflowExecutionTagsParams")).Return(int64(1), nil)

		err := repo.UpdateTags(ctx, id, tags)

		assert.NoError(t, err)
		mockQueries.AssertExpectations(t)

		call := mockQueries.Calls[0]
		params := call.Arguments[1].(sqlc.UpdateTestWorkflowExecutionTagsParams)
		assert.Equal(t, "test-id", params.ExecutionID)
		assert.Equal(t, "org-1", params.OrganizationID)
		assert.Equal(t, "env-1", params.EnvironmentID)

		var got map[string]string
		assert.NoError(t, json.Unmarshal(params.Tags, &got))
		assert.Equal(t, tags, got)
	})

	t.Run("NotFound", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		repo := &PostgresRepository{queries: mockQueries}
		ctx := context.Background()

		mockQueries.On("UpdateTestWorkflowExecutionTags", ctx, mock.AnythingOfType("sqlc.UpdateTestWorkflowExecutionTagsParams")).Return(int64(0), nil)

		err := repo.UpdateTags(ctx, "nonexistent-id", map[string]string{"key": "val"})

		assert.Error(t, err)
		assert.ErrorIs(t, err, pgx.ErrNoRows)
		mockQueries.AssertExpectations(t)
	})

	t.Run("Error", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		repo := &PostgresRepository{queries: mockQueries}
		ctx := context.Background()

		mockQueries.On("UpdateTestWorkflowExecutionTags", ctx, mock.AnythingOfType("sqlc.UpdateTestWorkflowExecutionTagsParams")).Return(int64(0), errors.New("db error"))

		err := repo.UpdateTags(ctx, "test-id", map[string]string{"key": "val"})

		assert.Error(t, err)
		assert.Contains(t, err.Error(), "db error")
		mockQueries.AssertExpectations(t)
	})
}

func TestPostgresRepository_DeleteByTestWorkflow(t *testing.T) {
	t.Run("Success", func(t *testing.T) {

		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		mockSeq := &MockSequenceRepository{}
		repo := &PostgresRepository{
			queries:            mockQueries,
			sequenceRepository: mockSeq,
			organizationID:     "org-id",
			environmentID:      "env-id",
		}

		ctx := context.Background()
		workflowName := "test-workflow"

		mockSeq.On("DeleteExecutionNumber", ctx, workflowName, sequence.ExecutionTypeTestWorkflow).Return(nil)
		mockQueries.On("DeleteTestWorkflowExecutionsByTestWorkflow", ctx, sqlc.DeleteTestWorkflowExecutionsByTestWorkflowParams{OrganizationID: "org-id", EnvironmentID: "env-id", WorkflowName: workflowName}).Return(nil)

		err := repo.DeleteByTestWorkflow(ctx, workflowName)

		assert.NoError(t, err)
		mockQueries.AssertExpectations(t)
		mockSeq.AssertExpectations(t)
	})

	t.Run("SequenceError", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		mockSeq := &MockSequenceRepository{}
		repo := &PostgresRepository{
			queries:            mockQueries,
			sequenceRepository: mockSeq,
		}

		ctx := context.Background()
		workflowName := "test-workflow"

		mockSeq.On("DeleteExecutionNumber", ctx, workflowName, sequence.ExecutionTypeTestWorkflow).Return(errors.New("sequence error"))

		err := repo.DeleteByTestWorkflow(ctx, workflowName)

		assert.Error(t, err)
		assert.Contains(t, err.Error(), "sequence error")
		mockSeq.AssertExpectations(t)
	})
}

func TestPostgresRepository_GetTestWorkflowMetrics(t *testing.T) {
	mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
	repo := &PostgresRepository{queries: mockQueries}

	t.Run("Success", func(t *testing.T) {
		ctx := context.Background()
		name := "test-workflow"
		limit := 10
		last := 7

		rows := []sqlc.GetTestWorkflowMetricsRow{
			{
				ExecutionID: "exec1",
				GroupID:     pgtype.Text{String: "group1", Valid: true},
				Duration:    pgtype.Text{String: "5m", Valid: true},
				DurationMs:  pgtype.Int4{Int32: 300000, Valid: true},
				Status:      pgtype.Text{String: string(testkube.PASSED_TestWorkflowStatus), Valid: true},
				Name:        "execution1",
				StartTime:   pgtype.Timestamptz{Time: time.Now(), Valid: true},
				RunnerID:    pgtype.Text{String: "runner1", Valid: true},
			},
			{
				ExecutionID:       "exec2",
				Status:            pgtype.Text{String: string(testkube.CANCELED_TestWorkflowStatus), Valid: true},
				StatusDetailsType: string(testkube.StatusDetailsTypeExecutionFailure),
			},
		}

		params := sqlc.GetTestWorkflowMetricsParams{
			WorkflowName: name,
			LastNDays:    int32(last),
			Lmt:          int32(limit),
		}

		mockQueries.On("GetTestWorkflowMetrics", ctx, params).Return(rows, nil)

		result, err := repo.GetTestWorkflowMetrics(ctx, name, limit, last)

		assert.NoError(t, err)
		assert.Len(t, result.Executions, 2)
		assert.Equal(t, "exec1", result.Executions[0].ExecutionId)
		assert.Equal(t, int32(1), result.FailedExecutions)
		mockQueries.AssertExpectations(t)
	})
}

func TestPostgresRepository_GetNextExecutionNumber(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		mockSeq := &MockSequenceRepository{}
		repo := &PostgresRepository{
			sequenceRepository: mockSeq,
		}

		ctx := context.Background()
		name := "test-workflow"
		expectedNumber := 5

		mockSeq.On("GetNextExecutionNumber", ctx, name, sequence.ExecutionTypeTestWorkflow).Return(expectedNumber, nil)

		result, err := repo.GetNextExecutionNumber(ctx, name)

		assert.NoError(t, err)
		assert.Equal(t, int32(expectedNumber), result)
		mockSeq.AssertExpectations(t)
	})

	t.Run("NoSequenceRepository", func(t *testing.T) {
		repo := &PostgresRepository{
			sequenceRepository: nil,
		}
		ctx := context.Background()
		name := "test-workflow"

		result, err := repo.GetNextExecutionNumber(ctx, name)

		assert.Error(t, err)
		assert.Equal(t, int32(0), result)
		assert.Contains(t, err.Error(), "no sequence repository provided")
	})
}

func TestPostgresRepository_Assign(t *testing.T) {
	mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
	repo := &PostgresRepository{queries: mockQueries}

	t.Run("Success", func(t *testing.T) {
		ctx := context.Background()
		id := "test-id"
		prevRunnerID := "old-runner"
		newRunnerID := "new-runner"
		assignedAt := time.Now()

		params := sqlc.AssignTestWorkflowExecutionParams{
			ID:           id,
			PrevRunnerID: prevRunnerID,
			NewRunnerID:  newRunnerID,
			AssignedAt:   toPgTimestamp(assignedAt),
		}

		mockQueries.On("AssignTestWorkflowExecution", ctx, params).Return(id, nil)

		result, err := repo.Assign(ctx, id, prevRunnerID, newRunnerID, &assignedAt)

		assert.NoError(t, err)
		assert.True(t, result)
		mockQueries.AssertExpectations(t)
	})

	t.Run("NotFound", func(t *testing.T) {
		ctx := context.Background()
		id := "test-id"
		prevRunnerID := "old-runner"
		newRunnerID := "new-runner"
		assignedAt := time.Now()

		params := sqlc.AssignTestWorkflowExecutionParams{
			ID:           id,
			PrevRunnerID: prevRunnerID,
			NewRunnerID:  newRunnerID,
			AssignedAt:   toPgTimestamp(assignedAt),
		}

		mockQueries.On("AssignTestWorkflowExecution", ctx, params).Return("", pgx.ErrNoRows)

		result, err := repo.Assign(ctx, id, prevRunnerID, newRunnerID, &assignedAt)

		assert.NoError(t, err)
		assert.False(t, result)
		mockQueries.AssertExpectations(t)
	})
}

func TestPostgresRepository_AbortIfQueued(t *testing.T) {

	t.Run("Success", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		mockDB := &MockDatabaseInterface{}
		mockTx := &MockTx{}
		repo := &PostgresRepository{
			db:      mockDB,
			queries: mockQueries,
		}

		ctx := context.Background()
		id := "test-id"

		// Mock transaction
		mockDB.On("Begin", ctx).Return(mockTx, nil)
		mockTx.On("Rollback", ctx).Return(nil)
		mockTx.On("Commit", ctx).Return(nil)
		mockQueries.On("WithTx", mockTx).Return(mockQueries)

		// Mock abort operations
		mockQueries.On("AbortTestWorkflowExecutionIfQueued", ctx, mock.AnythingOfType("sqlc.AbortTestWorkflowExecutionIfQueuedParams")).Return(id, nil)
		mockQueries.On("AbortTestWorkflowResultIfQueued", ctx, mock.AnythingOfType("sqlc.AbortTestWorkflowResultIfQueuedParams")).Return(nil)

		result, err := repo.AbortIfQueued(ctx, id)

		assert.NoError(t, err)
		assert.True(t, result)
		mockQueries.AssertExpectations(t)
		mockDB.AssertExpectations(t)
		mockTx.AssertExpectations(t)
	})

	t.Run("NotFound", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		mockDB := &MockDatabaseInterface{}
		mockTx := &MockTx{}
		repo := &PostgresRepository{
			db:      mockDB,
			queries: mockQueries,
		}

		ctx := context.Background()
		id := "test-id"

		// Mock transaction
		mockDB.On("Begin", ctx).Return(mockTx, nil)
		mockTx.On("Rollback", ctx).Return(nil)
		mockQueries.On("WithTx", mockTx).Return(mockQueries)

		// Mock abort operations - execution not found
		mockQueries.On("AbortTestWorkflowExecutionIfQueued", ctx, mock.AnythingOfType("sqlc.AbortTestWorkflowExecutionIfQueuedParams")).Return("", pgx.ErrNoRows)

		result, err := repo.AbortIfQueued(ctx, id)

		assert.NoError(t, err)
		assert.False(t, result)
		mockQueries.AssertExpectations(t)
		mockDB.AssertExpectations(t)
		mockTx.AssertExpectations(t)
	})
}

// Test helper functions
func TestTypeConversionHelpers(t *testing.T) {
	t.Run("toPgText", func(t *testing.T) {
		// Test with non-empty string
		result := toPgText("test")
		assert.True(t, result.Valid)
		assert.Equal(t, "test", result.String)

		// Test with empty string
		result = toPgText("")
		assert.False(t, result.Valid)
	})

	t.Run("fromPgText", func(t *testing.T) {
		// Test with valid pgtype.Text
		pgText := pgtype.Text{String: "test", Valid: true}
		result := fromPgText(pgText)
		assert.Equal(t, "test", result)

		// Test with invalid pgtype.Text
		pgText = pgtype.Text{Valid: false}
		result = fromPgText(pgText)
		assert.Equal(t, "", result)
	})

	t.Run("toPgBool", func(t *testing.T) {
		result := toPgBool(true)
		assert.True(t, result.Valid)
		assert.True(t, result.Bool)

		result = toPgBool(false)
		assert.True(t, result.Valid)
		assert.False(t, result.Bool)
	})

	t.Run("fromPgBool", func(t *testing.T) {
		// Test with valid pgtype.Bool
		pgBool := pgtype.Bool{Bool: true, Valid: true}
		result := fromPgBool(pgBool)
		assert.True(t, result)

		// Test with invalid pgtype.Bool
		pgBool = pgtype.Bool{Valid: false}
		result = fromPgBool(pgBool)
		assert.False(t, result)
	})
}

func TestBuildTestWorkflowExecutionParams(t *testing.T) {
	repo := &PostgresRepository{}
	filter := testworkflow.NewExecutionsFilter().WithName("test-workflow")

	params, err := repo.buildTestWorkflowExecutionParams(filter)

	assert.NoError(t, err)
	assert.Equal(t, "test-workflow", params.WorkflowName)
}

func TestParseSelectorToText(t *testing.T) {
	repo := &PostgresRepository{}

	t.Run("empty selector", func(t *testing.T) {
		keys, conditions := repo.parseSelectorToText("")
		assert.Equal(t, []string{""}, keys)
		assert.Equal(t, []string{}, conditions)
	})

	t.Run("single key exists", func(t *testing.T) {
		keys, conditions := repo.parseSelectorToText("env")
		assert.Equal(t, []string{"env"}, keys)
		assert.Equal(t, []string{}, conditions)
	})

	t.Run("single key=value", func(t *testing.T) {
		keys, conditions := repo.parseSelectorToText("env=prod")
		assert.Equal(t, []string{}, keys)
		assert.Equal(t, []string{"env=prod"}, conditions)
	})

	t.Run("multiple keys", func(t *testing.T) {
		keys, conditions := repo.parseSelectorToText("env,team")
		assert.Equal(t, []string{"env", "team"}, keys)
		assert.Equal(t, []string{}, conditions)
	})

	t.Run("multiple key=value pairs", func(t *testing.T) {
		keys, conditions := repo.parseSelectorToText("env=prod,team=backend")
		assert.Equal(t, []string{}, keys)
		assert.Equal(t, []string{"env=prod", "team=backend"}, conditions)
	})

	t.Run("mixed keys and key=value", func(t *testing.T) {
		keys, conditions := repo.parseSelectorToText("env,team=backend,version")
		assert.Equal(t, []string{"env", "version"}, keys)
		assert.Equal(t, []string{"team=backend"}, conditions)
	})

	t.Run("key with dots escaped", func(t *testing.T) {
		keys, conditions := repo.parseSelectorToText("app.kubernetes.io/name")
		assert.Equal(t, []string{"app．kubernetes．io/name"}, keys)
		assert.Equal(t, []string{}, conditions)
	})

	t.Run("key=value with dots in key escaped", func(t *testing.T) {
		keys, conditions := repo.parseSelectorToText("app.kubernetes.io/name=myapp")
		assert.Equal(t, []string{}, keys)
		assert.Equal(t, []string{"app．kubernetes．io/name=myapp"}, conditions)
	})
}

func TestParseTagSelectorToText(t *testing.T) {
	repo := &PostgresRepository{}

	t.Run("empty selector", func(t *testing.T) {
		keys, conditions := repo.parseTagSelectorToText("")
		assert.Equal(t, []string{""}, keys)
		assert.Equal(t, []string{}, conditions)
	})

	t.Run("single key exists", func(t *testing.T) {
		keys, conditions := repo.parseTagSelectorToText("env")
		assert.Equal(t, []string{"env"}, keys)
		assert.Equal(t, []string{}, conditions)
	})

	t.Run("single key=value", func(t *testing.T) {
		keys, conditions := repo.parseTagSelectorToText("env=prod")
		assert.Equal(t, []string{}, keys)
		assert.Equal(t, []string{"env=prod"}, conditions)
	})

	t.Run("multiple keys", func(t *testing.T) {
		keys, conditions := repo.parseTagSelectorToText("env,team")
		assert.Equal(t, []string{"env", "team"}, keys)
		assert.Equal(t, []string{}, conditions)
	})

	t.Run("multiple key=value pairs", func(t *testing.T) {
		keys, conditions := repo.parseTagSelectorToText("env=prod,team=backend")
		assert.Equal(t, []string{}, keys)
		assert.Equal(t, []string{"env=prod", "team=backend"}, conditions)
	})

	t.Run("mixed keys and key=value", func(t *testing.T) {
		keys, conditions := repo.parseTagSelectorToText("env,team=backend,version")
		assert.Equal(t, []string{"env", "version"}, keys)
		assert.Equal(t, []string{"team=backend"}, conditions)
	})

	t.Run("with spaces around comma separators", func(t *testing.T) {
		keys, conditions := repo.parseTagSelectorToText("env , team=backend , version")
		assert.Equal(t, []string{"env", "version"}, keys)
		assert.Equal(t, []string{"team=backend"}, conditions)
	})

	t.Run("key with dots escaped", func(t *testing.T) {
		keys, conditions := repo.parseTagSelectorToText("app.kubernetes.io/name")
		assert.Equal(t, []string{"app．kubernetes．io/name"}, keys)
		assert.Equal(t, []string{}, conditions)
	})

	t.Run("key=value with dots in key escaped", func(t *testing.T) {
		keys, conditions := repo.parseTagSelectorToText("app.kubernetes.io/name=myapp")
		assert.Equal(t, []string{}, keys)
		assert.Equal(t, []string{"app．kubernetes．io/name=myapp"}, conditions)
	})
}

func TestParseLabelSelectorToText(t *testing.T) {
	repo := &PostgresRepository{}

	t.Run("empty label selector", func(t *testing.T) {
		selector := &testworkflow.LabelSelector{Or: []testworkflow.Label{}}
		keys, conditions := repo.parseLabelSelectorToText(selector)
		assert.Equal(t, []string{}, keys)
		assert.Equal(t, []string{}, conditions)
	})

	t.Run("single label with value", func(t *testing.T) {
		value := "prod"
		selector := &testworkflow.LabelSelector{Or: []testworkflow.Label{
			{Key: "env", Value: &value},
		}}
		keys, conditions := repo.parseLabelSelectorToText(selector)
		assert.Equal(t, []string{}, keys)
		assert.Equal(t, []string{"env=prod"}, conditions)
	})

	t.Run("single label exists", func(t *testing.T) {
		exists := true
		selector := &testworkflow.LabelSelector{Or: []testworkflow.Label{
			{Key: "env", Exists: &exists},
		}}
		keys, conditions := repo.parseLabelSelectorToText(selector)
		assert.Equal(t, []string{"env"}, keys)
		assert.Equal(t, []string{}, conditions)
	})

	t.Run("single label not exists", func(t *testing.T) {
		exists := false
		selector := &testworkflow.LabelSelector{Or: []testworkflow.Label{
			{Key: "env", Exists: &exists},
		}}
		keys, conditions := repo.parseLabelSelectorToText(selector)
		assert.Equal(t, []string{"env:not_exists"}, keys)
		assert.Equal(t, []string{}, conditions)
	})

	t.Run("multiple labels with values", func(t *testing.T) {
		value1 := "prod"
		value2 := "backend"
		selector := &testworkflow.LabelSelector{Or: []testworkflow.Label{
			{Key: "env", Value: &value1},
			{Key: "team", Value: &value2},
		}}
		keys, conditions := repo.parseLabelSelectorToText(selector)
		assert.Equal(t, []string{}, keys)
		assert.Equal(t, []string{"env=prod", "team=backend"}, conditions)
	})

	t.Run("mixed exists and value labels", func(t *testing.T) {
		value := "prod"
		exists := true
		selector := &testworkflow.LabelSelector{Or: []testworkflow.Label{
			{Key: "env", Value: &value},
			{Key: "team", Exists: &exists},
		}}
		keys, conditions := repo.parseLabelSelectorToText(selector)
		assert.Equal(t, []string{"team"}, keys)
		assert.Equal(t, []string{"env=prod"}, conditions)
	})

	t.Run("mixed not_exists and value labels", func(t *testing.T) {
		value := "prod"
		exists := false
		selector := &testworkflow.LabelSelector{Or: []testworkflow.Label{
			{Key: "env", Value: &value},
			{Key: "deprecated", Exists: &exists},
		}}
		keys, conditions := repo.parseLabelSelectorToText(selector)
		assert.Equal(t, []string{"deprecated:not_exists"}, keys)
		assert.Equal(t, []string{"env=prod"}, conditions)
	})

	t.Run("key with dots escaped", func(t *testing.T) {
		exists := true
		selector := &testworkflow.LabelSelector{Or: []testworkflow.Label{
			{Key: "app.kubernetes.io/name", Exists: &exists},
		}}
		keys, conditions := repo.parseLabelSelectorToText(selector)
		assert.Equal(t, []string{"app．kubernetes．io/name"}, keys)
		assert.Equal(t, []string{}, conditions)
	})

	t.Run("key=value with dots in key escaped", func(t *testing.T) {
		value := "myapp"
		selector := &testworkflow.LabelSelector{Or: []testworkflow.Label{
			{Key: "app.kubernetes.io/name", Value: &value},
		}}
		keys, conditions := repo.parseLabelSelectorToText(selector)
		assert.Equal(t, []string{}, keys)
		assert.Equal(t, []string{"app．kubernetes．io/name=myapp"}, conditions)
	})
}

func TestPopulateConfigParams(t *testing.T) {
	resolvedWorkflow := &testkube.TestWorkflow{
		Spec: &testkube.TestWorkflowSpec{
			Config: map[string]testkube.TestWorkflowParameterSchema{
				"param1": {
					Sensitive: true,
				},
				"param2": {
					Default_: &testkube.BoxedString{
						Value: "default-value",
					},
				},
			},
		},
	}

	configParams := map[string]testkube.TestWorkflowExecutionConfigValue{
		"param2": {
			Value: "custom-value",
		},
	}

	result := populateConfigParams(resolvedWorkflow, configParams)

	assert.Len(t, result, 2)
	assert.True(t, result["param1"].Sensitive)
	assert.True(t, result["param1"].EmptyValue)
	assert.Equal(t, "custom-value", result["param2"].Value)
	assert.Equal(t, "default-value", result["param2"].DefaultValue)
}

func TestPostgresRepository_SilentModeInsert(t *testing.T) {
	t.Run("SilentModeIsSerializedOnInsert", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		mockDB := &MockDatabaseInterface{}
		mockTx := &MockTx{}
		repo := &PostgresRepository{
			db:      mockDB,
			queries: mockQueries,
		}

		ctx := context.Background()
		execution := createTestExecution()
		execution.SilentMode = &testkube.SilentMode{
			Health:  true,
			Metrics: true,
		}

		mockDB.On("Begin", ctx).Return(mockTx, nil)
		mockTx.On("Rollback", ctx).Return(nil)
		mockTx.On("Commit", ctx).Return(nil)
		mockQueries.On("WithTx", mockTx).Return(mockQueries)

		var capturedParams sqlc.InsertTestWorkflowExecutionParams
		mockQueries.On("InsertTestWorkflowExecution", ctx, mock.MatchedBy(func(p sqlc.InsertTestWorkflowExecutionParams) bool {
			capturedParams = p
			return true
		})).Return(nil)
		mockQueries.On("InsertTestWorkflowResult", ctx, mock.AnythingOfType("sqlc.InsertTestWorkflowResultParams")).Return(nil)
		mockQueries.On("InsertTestWorkflow", ctx, mock.AnythingOfType("sqlc.InsertTestWorkflowParams")).Return(nil)

		err := repo.Insert(ctx, *execution)

		assert.NoError(t, err)
		// Verify SilentMode was serialized as JSONB
		assert.NotEmpty(t, capturedParams.SilentMode)
		var silentMode testkube.SilentMode
		assert.NoError(t, json.Unmarshal(capturedParams.SilentMode, &silentMode))
		assert.True(t, silentMode.Health)
		assert.True(t, silentMode.Metrics)
	})

	t.Run("NilSilentModeIsSerializedAsNullOnInsert", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		mockDB := &MockDatabaseInterface{}
		mockTx := &MockTx{}
		repo := &PostgresRepository{
			db:      mockDB,
			queries: mockQueries,
		}

		ctx := context.Background()
		execution := createTestExecution()
		execution.SilentMode = nil

		mockDB.On("Begin", ctx).Return(mockTx, nil)
		mockTx.On("Rollback", ctx).Return(nil)
		mockTx.On("Commit", ctx).Return(nil)
		mockQueries.On("WithTx", mockTx).Return(mockQueries)

		var capturedParams sqlc.InsertTestWorkflowExecutionParams
		mockQueries.On("InsertTestWorkflowExecution", ctx, mock.MatchedBy(func(p sqlc.InsertTestWorkflowExecutionParams) bool {
			capturedParams = p
			return true
		})).Return(nil)
		mockQueries.On("InsertTestWorkflowResult", ctx, mock.AnythingOfType("sqlc.InsertTestWorkflowResultParams")).Return(nil)
		mockQueries.On("InsertTestWorkflow", ctx, mock.AnythingOfType("sqlc.InsertTestWorkflowParams")).Return(nil)

		err := repo.Insert(ctx, *execution)

		assert.NoError(t, err)
		assert.Nil(t, capturedParams.SilentMode)
	})
}

func TestPostgresRepository_SilentModeGet(t *testing.T) {
	t.Run("SilentModeIsDeserializedOnGet", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		mockDB := &MockDatabaseInterface{}
		repo := &PostgresRepository{
			db:             mockDB,
			queries:        mockQueries,
			organizationID: "org-id",
			environmentID:  "env-id",
		}

		ctx := context.Background()
		row := createTestRow()
		silentModeJSON, _ := json.Marshal(testkube.SilentMode{Health: true, Webhooks: true})
		row.SilentMode = silentModeJSON

		mockQueries.On("GetTestWorkflowExecution", ctx, sqlc.GetTestWorkflowExecutionParams{ID: "test-id", OrganizationID: "org-id", EnvironmentID: "env-id"}).Return(row, nil)

		result, err := repo.Get(ctx, "test-id")

		assert.NoError(t, err)
		assert.NotNil(t, result.SilentMode)
		assert.True(t, result.SilentMode.Health)
		assert.True(t, result.SilentMode.Webhooks)
		assert.False(t, result.SilentMode.Metrics)
	})

	t.Run("NilSilentModeOnGet", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		mockDB := &MockDatabaseInterface{}
		repo := &PostgresRepository{
			db:             mockDB,
			queries:        mockQueries,
			organizationID: "org-id",
			environmentID:  "env-id",
		}

		ctx := context.Background()
		row := createTestRow()
		row.SilentMode = nil

		mockQueries.On("GetTestWorkflowExecution", ctx, sqlc.GetTestWorkflowExecutionParams{ID: "test-id", OrganizationID: "org-id", EnvironmentID: "env-id"}).Return(row, nil)

		result, err := repo.Get(ctx, "test-id")

		assert.NoError(t, err)
		assert.Nil(t, result.SilentMode)
	})
}

func TestPostgresRepository_GetFinished_SilentMode(t *testing.T) {
	t.Run("SilentModeIsPopulatedFromGetFinished", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		repo := &PostgresRepository{queries: mockQueries, organizationID: "org-id", environmentID: "env-id"}
		ctx := context.Background()

		row := createTestRow()
		row.Status = pgtype.Text{String: "passed", Valid: true}
		silentModeJSON, _ := json.Marshal(testkube.SilentMode{Insights: true})
		row.SilentMode = silentModeJSON

		rows := []sqlc.GetFinishedTestWorkflowExecutionsRow{
			sqlc.GetFinishedTestWorkflowExecutionsRow(row),
		}

		filter := createTestFilter()
		mockQueries.On("GetFinishedTestWorkflowExecutions", ctx, mock.AnythingOfType("sqlc.GetFinishedTestWorkflowExecutionsParams")).Return(rows, nil)

		result, err := repo.GetFinished(ctx, filter)

		assert.NoError(t, err)
		assert.Len(t, result, 1)
		assert.NotNil(t, result[0].SilentMode)
		assert.True(t, result[0].SilentMode.Insights)
		assert.False(t, result[0].SilentMode.Health)
		mockQueries.AssertExpectations(t)
	})

	t.Run("ExecutionWithoutSilentModeReturnedFromGetFinished", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		repo := &PostgresRepository{queries: mockQueries, organizationID: "org-id", environmentID: "env-id"}
		ctx := context.Background()

		row := createTestRow()
		row.Status = pgtype.Text{String: "passed", Valid: true}
		row.SilentMode = nil

		rows := []sqlc.GetFinishedTestWorkflowExecutionsRow{
			sqlc.GetFinishedTestWorkflowExecutionsRow(row),
		}

		filter := createTestFilter()
		mockQueries.On("GetFinishedTestWorkflowExecutions", ctx, mock.AnythingOfType("sqlc.GetFinishedTestWorkflowExecutionsParams")).Return(rows, nil)

		result, err := repo.GetFinished(ctx, filter)

		assert.NoError(t, err)
		assert.Len(t, result, 1)
		assert.Nil(t, result[0].SilentMode)
		mockQueries.AssertExpectations(t)
	})
}

func TestPostgresRepository_GetFinished_ByWorkflowFastPath(t *testing.T) {
	t.Run("RoutesToByWorkflowQueryWithNameAndEndDate", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		repo := &PostgresRepository{
			queries:        mockQueries,
			organizationID: "org-1",
			environmentID:  "env-1",
		}
		ctx := context.Background()

		until := time.Date(2026, 6, 26, 12, 0, 0, 0, time.UTC)
		filter := testworkflow.NewExecutionsFilter().
			WithName("cloud-ui-e2e").
			WithPageSize(10).
			WithEndDate(until)

		expectedParams := sqlc.GetFinishedTestWorkflowExecutionsByWorkflowParams{
			OrganizationID: "org-1",
			EnvironmentID:  "env-1",
			WorkflowName:   pgtype.Text{String: "cloud-ui-e2e", Valid: true},
			EndDate:        pgtype.Timestamptz{Time: until, Valid: true},
			Fst:            0,
			Lmt:            int32(10),
		}
		rows := []sqlc.GetFinishedTestWorkflowExecutionsByWorkflowRow{
			sqlc.GetFinishedTestWorkflowExecutionsByWorkflowRow(createTestRow()),
		}

		mockQueries.On("GetFinishedTestWorkflowExecutionsByWorkflow", ctx, expectedParams).Return(rows, nil)

		result, err := repo.GetFinished(ctx, filter)

		assert.NoError(t, err)
		assert.Len(t, result, 1)
		mockQueries.AssertExpectations(t)
		mockQueries.AssertNotCalled(t, "GetFinishedTestWorkflowExecutions")
	})

	t.Run("FallsBackWhenExtraFiltersPresent", func(t *testing.T) {
		mockQueries := &MockTestWorkflowExecutionQueriesInterface{}
		repo := &PostgresRepository{
			queries:        mockQueries,
			organizationID: "org-1",
			environmentID:  "env-1",
		}
		ctx := context.Background()

		filter := testworkflow.NewExecutionsFilter().
			WithName("cloud-ui-e2e").
			WithPageSize(10).
			WithEndDate(time.Now()).
			WithStatus("passed")

		mockQueries.On("GetFinishedTestWorkflowExecutions", ctx, mock.AnythingOfType("sqlc.GetFinishedTestWorkflowExecutionsParams")).
			Return([]sqlc.GetFinishedTestWorkflowExecutionsRow{}, nil)

		_, err := repo.GetFinished(ctx, filter)

		assert.NoError(t, err)
		mockQueries.AssertExpectations(t)
		mockQueries.AssertNotCalled(t, "GetFinishedTestWorkflowExecutionsByWorkflow")
	})
}

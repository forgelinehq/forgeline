package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/forgelinehq/forgeline/internal/authn"
	"github.com/forgelinehq/forgeline/internal/pipeline"
	"github.com/forgelinehq/forgeline/internal/store"
)

// maxPipelineBytes caps the pipeline YAML in a submission.
const maxPipelineBytes = 1 << 20

// Handler returns the HTTP handler for the API.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	index, assets := uiHandler()
	mux.Handle("GET /{$}", index)
	mux.Handle("GET /ui/", assets)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.Handle("POST /v1/runs", s.requireRole(authn.Developer, s.handleSubmit))
	mux.Handle("GET /v1/runs", s.requireRole(authn.Viewer, s.handleList))
	mux.Handle("GET /v1/runs/{id}", s.requireRole(authn.Viewer, s.handleGet))
	// Personal API tokens and the MCP endpoint (note 020). /mcp authenticates by itself: only a personal token works there.
	mux.Handle("GET /v1/tokens", s.requireRole(authn.Viewer, s.handleListTokens))
	mux.Handle("POST /v1/tokens", s.requireRole(authn.Viewer, s.handleCreateToken))
	mux.Handle("DELETE /v1/tokens/{id}", s.requireRole(authn.Viewer, s.handleRevokeToken))
	mux.HandleFunc("POST /mcp", s.handleMCP)
	mux.HandleFunc("POST /mcp/engine/{token}", s.handleEngineMCP) // the agent engine's own program, on this machine only
	mux.Handle("GET /v1/runs/{id}/failure", s.requireRole(authn.Viewer, s.handleRunFailure))
	mux.Handle("POST /v1/runs/{id}/cancel", s.requireRole(authn.Developer, s.handleCancel))
	mux.Handle("GET /v1/runs/{id}/steps/{step}/logs", s.requireRole(authn.Viewer, s.handleLogs))

	// Accounts and sessions. State, setup and login are open by design; setup needs the server token.
	mux.HandleFunc("GET /v1/auth/state", s.handleAuthState)
	mux.HandleFunc("POST /v1/auth/setup", s.handleSetup)
	mux.HandleFunc("POST /v1/auth/login", s.handleLogin)
	mux.HandleFunc("GET /v1/auth/oidc/start", s.handleOIDCStart)
	mux.HandleFunc("GET /v1/auth/oidc/callback", s.handleOIDCCallback)
	mux.Handle("GET /v1/settings/sso", s.requireRole(authn.Admin, s.handleGetSSO))
	mux.Handle("GET /v1/settings/approvals", s.requireRole(authn.Developer, s.handleGetApprovalRules))
	mux.Handle("PUT /v1/settings/approvals", s.requireRole(authn.Admin, s.handlePutApprovalRules))
	mux.Handle("GET /v1/settings/resource-types", s.requireRole(authn.Developer, s.handleGetResourceTypes))
	mux.Handle("PUT /v1/settings/resource-types", s.requireRole(authn.Admin, s.handlePutResourceTypes))
	mux.Handle("GET /v1/resource-types/search", s.requireRole(authn.Developer, s.handleSearchResourceTypes))
	mux.Handle("GET /v1/resource-types/{type}", s.requireRole(authn.Developer, s.handleResourceType))
	mux.Handle("GET /v1/settings/policy-packs", s.requireRole(authn.Developer, s.handleGetPolicyPacks))
	mux.Handle("PUT /v1/settings/policy-packs", s.requireRole(authn.Admin, s.handlePutPolicyPacks))
	mux.Handle("PUT /v1/settings/sso", s.requireRole(authn.Admin, s.handlePutSSO))
	mux.Handle("POST /v1/settings/sso/test", s.requireRole(authn.Admin, s.handleTestSSO))
	mux.Handle("POST /v1/auth/logout", s.requireRole(authn.Viewer, s.handleLogout))
	mux.Handle("POST /v1/me/password", s.requireRole(authn.Viewer, s.handleChangeOwnPassword))
	mux.Handle("GET /v1/users", s.requireRole(authn.Admin, s.handleListUsers))
	mux.Handle("POST /v1/users", s.requireRole(authn.Admin, s.handleCreateUser))
	mux.Handle("PATCH /v1/users/{id}", s.requireRole(authn.Admin, s.handleUpdateUser))
	mux.Handle("DELETE /v1/users/{id}", s.requireRole(authn.Admin, s.handleDeleteUser))
	mux.Handle("GET /v1/audit", s.requireRole(authn.Admin, s.handleAudit))
	mux.Handle("GET /v1/activity", s.requireRole(authn.Developer, s.handleMyActivity))
	mux.Handle("GET /v1/notifications", s.requireRole(authn.Admin, s.handleNotices))
	mux.Handle("POST /v1/notifications/read", s.requireRole(authn.Admin, s.handleNoticesRead))
	mux.Handle("PUT /v1/notifications/webhook", s.requireRole(authn.Admin, s.handlePutWebhook))
	mux.Handle("DELETE /v1/notifications/webhook", s.requireRole(authn.Admin, s.handleDeleteWebhook))
	mux.Handle("POST /v1/notifications/webhook/test", s.requireRole(authn.Admin, s.handleTestWebhook))
	mux.Handle("GET /v1/audit/export", s.requireRole(authn.Admin, s.handleAuditExport))
	mux.Handle("GET /v1/settings/audit", s.requireRole(authn.Admin, s.handleGetAuditSettings))
	mux.Handle("PUT /v1/settings/audit", s.requireRole(authn.Admin, s.handlePutAuditSettings))

	mux.Handle("GET /v1/overview", s.requireRole(authn.Viewer, s.handleOverview))
	mux.Handle("POST /v1/pipelines/validate", s.requireRole(authn.Viewer, s.handleValidatePipeline))
	mux.Handle("GET /v1/pipelines", s.requireRole(authn.Viewer, s.handleListPipelines))
	mux.Handle("POST /v1/pipelines", s.requireRole(authn.Developer, s.handleCreatePipeline))
	mux.Handle("GET /v1/pipelines/{id}", s.requireRole(authn.Viewer, s.handleGetPipeline))
	mux.Handle("PUT /v1/pipelines/{id}", s.requireRole(authn.Developer, s.handleUpdatePipeline))
	mux.Handle("DELETE /v1/pipelines/{id}", s.requireRole(authn.Developer, s.handleDeletePipeline))
	mux.Handle("POST /v1/pipelines/{id}/run", s.requireRole(authn.Developer, s.handleRunPipeline))
	mux.Handle("POST /v1/pipelines/{id}/versions/{version}/restore", s.requireRole(authn.Developer, s.handleRestorePipeline))
	mux.Handle("GET /v1/infra/runtime", s.requireRole(authn.Viewer, s.handleRuntime))
	mux.Handle("GET /v1/infra/aws", s.requireRole(authn.Viewer, s.handleAWS))
	mux.Handle("GET /v1/ai/workflows", s.requireRole(authn.Developer, s.handleListWorkflows))
	mux.Handle("GET /v1/ai/workflows/{id}", s.requireRole(authn.Developer, s.handleGetWorkflow))
	mux.Handle("POST /v1/ai/workflows", s.requireRole(authn.Developer, s.handleCreateWorkflow))
	mux.Handle("POST /v1/ai/workflows/{id}/versions", s.requireRole(authn.Developer, s.handleWorkflowVersion))
	mux.Handle("POST /v1/ai/workflows/{id}/rollback", s.requireRole(authn.Developer, s.handleWorkflowRollback))
	mux.Handle("POST /v1/ai/workflows/{id}/disable", s.requireRole(authn.Developer, s.handleWorkflowEnable(true)))
	mux.Handle("POST /v1/ai/workflows/{id}/enable", s.requireRole(authn.Developer, s.handleWorkflowEnable(false)))
	mux.Handle("DELETE /v1/ai/workflows/{id}", s.requireRole(authn.Developer, s.handleArchiveWorkflow))
	mux.Handle("POST /v1/ai/workflows/{id}/restore", s.requireRole(authn.Developer, s.handleRestoreWorkflow))
	mux.Handle("POST /v1/ai/workflows/{id}/run", s.requireRole(authn.Developer, s.handleStartWorkflow))
	mux.Handle("POST /v1/ai/workflows/{id}/hook-secret", s.requireRole(authn.Admin, s.handleWorkflowHookSecret))
	mux.Handle("GET /v1/ai/workflow-runs", s.requireRole(authn.Developer, s.handleListWorkflowRuns))
	mux.Handle("GET /v1/ai/workflow-runs/{id}", s.requireRole(authn.Developer, s.handleGetWorkflowRun))
	mux.Handle("POST /v1/ai/workflow-runs/{id}/release", s.requireRole(authn.Admin, s.handleReleaseGate))
	mux.Handle("POST /v1/ai/workflow-runs/{id}/answer", s.requireRole(authn.Developer, s.handleAnswerWorkflow))
	mux.Handle("POST /v1/ai/workflow-runs/{id}/cancel", s.requireRole(authn.Developer, s.handleCancelWorkflowRun))
	mux.Handle("GET /v1/envs", s.requireRole(authn.Developer, s.handleListEnvs))
	mux.Handle("GET /v1/envs/templates", s.requireRole(authn.Developer, s.handleEnvTemplates))
	mux.Handle("GET /v1/envs/policy", s.requireRole(authn.Developer, s.handleEnvPolicy))
	mux.Handle("PUT /v1/envs/policy", s.requireRole(authn.Admin, s.handlePutEnvPolicy))
	mux.Handle("POST /v1/envs/estimate", s.requireRole(authn.Developer, s.handleEnvEstimate))
	mux.Handle("POST /v1/envs", s.requireRole(authn.Developer, s.handleRequestEnv))
	mux.Handle("GET /v1/envs/{id}", s.requireRole(authn.Developer, s.handleGetEnv))
	mux.Handle("POST /v1/envs/{id}/extend", s.requireRole(authn.Developer, s.handleExtendEnv))
	mux.Handle("POST /v1/envs/{id}/destroy", s.requireRole(authn.Developer, s.handleDestroyEnv))
	mux.Handle("GET /v1/k8s/clusters", s.requireRole(authn.Viewer, s.handleListK8sClusters))
	mux.Handle("POST /v1/k8s/clusters", s.requireRole(authn.Admin, s.handleAddK8sCluster))
	mux.Handle("DELETE /v1/k8s/clusters/{id}", s.requireRole(authn.Admin, s.handleDeleteK8sCluster))
	mux.Handle("GET /v1/k8s/clusters/{id}/resources", s.requireRole(authn.Viewer, s.handleK8sResources))
	mux.Handle("GET /v1/guard/findings", s.requireRole(authn.Viewer, s.handleGuardFindings))
	mux.Handle("GET /v1/guard/scans", s.requireRole(authn.Viewer, s.handleGuardScans))
	mux.Handle("POST /v1/guard/scan", s.requireRole(authn.Developer, s.handleGuardScan))
	mux.Handle("PUT /v1/guard/settings", s.requireRole(authn.Admin, s.handleGuardSettings))
	mux.Handle("POST /v1/guard/findings/{id}/accept", s.requireRole(authn.Admin, s.handleGuardAccept))
	mux.Handle("DELETE /v1/guard/findings/{id}/accept", s.requireRole(authn.Admin, s.handleGuardUnaccept))
	mux.Handle("GET /v1/ai/tools", s.requireRole(authn.Developer, s.handleListAITools))
	mux.Handle("GET /v1/ai/custom-tools", s.requireRole(authn.Developer, s.handleListCustomTools))
	mux.Handle("GET /v1/ai/custom-tools/{id}", s.requireRole(authn.Developer, s.handleGetCustomTool))
	mux.Handle("PUT /v1/ai/custom-tools/settings", s.requireRole(authn.Admin, s.handleCustomToolSettings))
	mux.Handle("POST /v1/ai/custom-tools", s.requireRole(authn.Developer, s.handleCreateCustomTool))
	mux.Handle("POST /v1/ai/custom-tools/{id}/versions", s.requireRole(authn.Developer, s.handleCustomToolVersion))
	mux.Handle("POST /v1/ai/custom-tools/{id}/versions/{n}/test", s.requireRole(authn.Developer, s.handleTestCustomTool))
	mux.Handle("POST /v1/ai/custom-tools/{id}/approval", s.requireRole(authn.Admin, s.handleApproveCustomTool))
	mux.Handle("DELETE /v1/ai/custom-tools/{id}/approval", s.requireRole(authn.Admin, s.handleWithdrawCustomTool))
	mux.Handle("DELETE /v1/ai/custom-tools/{id}", s.requireRole(authn.Developer, s.handleDeleteCustomTool))
	mux.Handle("GET /v1/ai/skills", s.requireRole(authn.Developer, s.handleListSkills))
	mux.Handle("GET /v1/ai/skills/{id}", s.requireRole(authn.Developer, s.handleGetSkill))
	mux.Handle("POST /v1/ai/skills", s.requireRole(authn.Developer, s.handleCreateSkill))
	mux.Handle("POST /v1/ai/skills/{id}/versions", s.requireRole(authn.Developer, s.handleSkillVersion))
	mux.Handle("POST /v1/ai/skills/{id}/rollback", s.requireRole(authn.Developer, s.handleSkillRollback))
	mux.Handle("DELETE /v1/ai/skills/{id}", s.requireRole(authn.Developer, s.handleDeleteSkill))
	mux.Handle("GET /v1/ai/agents", s.requireRole(authn.Developer, s.handleListAgents))
	mux.Handle("GET /v1/ai/agents/{id}", s.requireRole(authn.Developer, s.handleGetAgent))
	mux.Handle("GET /v1/ai/agents/{id}/export", s.requireRole(authn.Developer, s.handleExportAgent))
	mux.Handle("POST /v1/ai/agents", s.requireRole(authn.Developer, s.handleCreateAgent))
	mux.Handle("POST /v1/ai/agents/import", s.requireRole(authn.Developer, s.handleImportAgent))
	mux.Handle("POST /v1/ai/agents/{id}/versions", s.requireRole(authn.Developer, s.handleAgentVersion))
	mux.Handle("POST /v1/ai/agents/{id}/rollback", s.requireRole(authn.Developer, s.handleAgentRollback))
	mux.Handle("POST /v1/ai/agents/{id}/disable", s.requireRole(authn.Developer, s.handleAgentEnable(true)))
	mux.Handle("POST /v1/ai/agents/{id}/enable", s.requireRole(authn.Developer, s.handleAgentEnable(false)))
	mux.Handle("DELETE /v1/ai/agents/{id}", s.requireRole(authn.Developer, s.handleArchiveAgent))
	mux.Handle("POST /v1/ai/agents/{id}/restore", s.requireRole(authn.Developer, s.handleRestoreAgent))
	mux.Handle("PUT /v1/ai/agents/{id}/reports-to", s.requireRole(authn.Developer, s.handleAgentReportsTo))
	mux.Handle("POST /v1/ai/agents/{id}/push", s.requireRole(authn.Admin, s.handleProposePush))
	mux.Handle("PUT /v1/ai/agents/{id}/gate", s.requireRole(authn.Admin, s.handleAgentGate))
	mux.Handle("POST /v1/ai/agents/{id}/publish", s.requireRole(authn.Developer, s.handlePublish))
	mux.Handle("GET /v1/ai/pushes", s.requireRole(authn.Developer, s.handleListPushes))
	mux.Handle("GET /v1/traces", s.requireRole(authn.Developer, s.handleListTraces))
	mux.Handle("GET /v1/runbooks", s.requireRole(authn.Developer, s.handleListRunbooks))
	mux.Handle("POST /v1/runbooks", s.requireRole(authn.Developer, s.handleSaveRunbook))
	mux.Handle("GET /v1/runbooks/{id}", s.requireRole(authn.Developer, s.handleGetRunbook))
	mux.Handle("POST /v1/runbooks/{id}/versions", s.requireRole(authn.Developer, s.handleSaveRunbook))
	mux.Handle("POST /v1/runbooks/{id}/review", s.requireRole(authn.Admin, s.handleReviewRunbook))
	mux.Handle("POST /v1/runbooks/{id}/run", s.requireRole(authn.Developer, s.handleRunRunbook))
	mux.Handle("GET /v1/runbook-runs", s.requireRole(authn.Developer, s.handleListRunbookRuns))
	mux.Handle("GET /v1/runbook-runs/{id}", s.requireRole(authn.Developer, s.handleGetRunbookRun))
	mux.Handle("POST /v1/runbook-runs/{id}/approve", s.requireRole(authn.Admin, s.handleApproveRunbookRun))
	mux.Handle("POST /v1/runbook-runs/{id}/reject", s.requireRole(authn.Admin, s.handleDecideRunbookRun(true)))
	mux.Handle("POST /v1/runbook-runs/{id}/cancel", s.requireRole(authn.Developer, s.handleDecideRunbookRun(false)))
	mux.Handle("GET /v1/ai/evals", s.requireRole(authn.Developer, s.handleListSuites))
	mux.Handle("POST /v1/ai/evals", s.requireRole(authn.Developer, s.handleSaveSuite))
	mux.Handle("GET /v1/ai/evals/{id}", s.requireRole(authn.Developer, s.handleGetSuite))
	mux.Handle("PUT /v1/ai/evals/{id}", s.requireRole(authn.Developer, s.handleSaveSuite))
	mux.Handle("DELETE /v1/ai/evals/{id}", s.requireRole(authn.Developer, s.handleDeleteSuite))
	mux.Handle("POST /v1/ai/evals/{id}/run", s.requireRole(authn.Developer, s.handleRunSuite))
	mux.Handle("POST /v1/ai/evals/attack-suite", s.requireRole(authn.Developer, s.handleAttackSuite))
	mux.Handle("POST /v1/ai/evals/case-from-trace", s.requireRole(authn.Developer, s.handleCaseFromTrace))
	mux.Handle("GET /v1/ai/eval-runs", s.requireRole(authn.Developer, s.handleListEvalRuns))
	mux.Handle("GET /v1/ai/eval-runs/{id}", s.requireRole(authn.Developer, s.handleGetEvalRun))
	mux.Handle("GET /v1/settings/otel", s.requireRole(authn.Admin, s.handleGetOTel))
	mux.Handle("PUT /v1/settings/otel", s.requireRole(authn.Admin, s.handlePutOTel))
	mux.Handle("POST /v1/settings/otel/test", s.requireRole(authn.Admin, s.handleTestOTel))
	mux.Handle("GET /v1/traces/{id}", s.requireRole(authn.Developer, s.handleGetTrace))
	mux.Handle("GET /v1/ai/pushes/{id}", s.requireRole(authn.Developer, s.handleGetPush))
	mux.Handle("POST /v1/ai/pushes/{id}/approve", s.requireRole(authn.Admin, s.handleApprovePush))
	mux.Handle("POST /v1/ai/pushes/{id}/reject", s.requireRole(authn.Admin, s.handleDecidePush(true)))
	mux.Handle("POST /v1/ai/pushes/{id}/cancel", s.requireRole(authn.Admin, s.handleDecidePush(false)))
	mux.Handle("GET /v1/ai/registries", s.requireRole(authn.Admin, s.handleListRegistries))
	mux.Handle("POST /v1/ai/registries", s.requireRole(authn.Admin, s.handleSaveRegistry))
	mux.Handle("PUT /v1/ai/registries/{id}", s.requireRole(authn.Admin, s.handleSaveRegistry))
	mux.Handle("DELETE /v1/ai/registries/{id}", s.requireRole(authn.Admin, s.handleDeleteRegistry))
	mux.Handle("POST /v1/ai/registries/{id}/test", s.requireRole(authn.Admin, s.handleTestRegistry))
	mux.Handle("GET /v1/ai/team", s.requireRole(authn.Developer, s.handleTeam))
	mux.Handle("GET /v1/ai/teams", s.requireRole(authn.Developer, s.handleListTeams))
	mux.Handle("POST /v1/ai/teams", s.requireRole(authn.Developer, s.handleCreateTeam))
	mux.Handle("GET /v1/ai/teams/{id}", s.requireRole(authn.Developer, s.handleGetTeam))
	mux.Handle("PUT /v1/ai/teams/{id}", s.requireRole(authn.Developer, s.handleUpdateTeam))
	mux.Handle("DELETE /v1/ai/teams/{id}", s.requireRole(authn.Developer, s.handleDeleteTeam))
	mux.Handle("POST /v1/ai/teams/{id}/runs", s.requireRole(authn.Developer, s.handleStartTeamRun))
	mux.Handle("POST /v1/ai/teams/{id}/schedules", s.requireRole(authn.Developer, s.handleCreateTeamSchedule))
	mux.Handle("PUT /v1/ai/team-schedules/{sid}", s.requireRole(authn.Developer, s.handleUpdateTeamSchedule))
	mux.Handle("DELETE /v1/ai/team-schedules/{sid}", s.requireRole(authn.Developer, s.handleDeleteTeamSchedule))
	mux.Handle("GET /v1/ai/schedules", s.requireRole(authn.Developer, s.handleListSchedules))
	mux.Handle("POST /v1/ai/schedules/preview", s.requireRole(authn.Developer, s.handlePreviewSchedule))
	mux.Handle("POST /v1/ai/workflows/{id}/schedule/pause", s.requireRole(authn.Developer, s.handleWorkflowSchedulePause(true)))
	mux.Handle("POST /v1/ai/workflows/{id}/schedule/resume", s.requireRole(authn.Developer, s.handleWorkflowSchedulePause(false)))
	mux.Handle("GET /v1/ai/team-runs/{id}", s.requireRole(authn.Developer, s.handleGetTeamRun))
	mux.Handle("GET /v1/ai/usage", s.requireRole(authn.Developer, s.handleAIUsage))
	mux.Handle("GET /v1/missions", s.requireRole(authn.Developer, s.handleListMissions))
	mux.Handle("POST /v1/missions", s.requireRole(authn.Developer, s.handleStartMission))
	mux.Handle("GET /v1/missions/{id}", s.requireRole(authn.Developer, s.handleGetMission))
	mux.Handle("POST /v1/missions/{id}/cancel", s.requireRole(authn.Developer, s.handleCancelMission))
	mux.Handle("PUT /v1/ai/agents/{id}/budget", s.requireRole(authn.Admin, s.handleAgentBudget))
	mux.Handle("GET /v1/blueprints", s.requireRole(authn.Developer, s.handleListBlueprints))
	mux.Handle("POST /v1/blueprints", s.requireRole(authn.Developer, s.handleCreateBlueprint))
	mux.Handle("POST /v1/blueprints/check", s.requireRole(authn.Developer, s.handleCheckBlueprint))
	mux.Handle("GET /v1/blueprints/{id}", s.requireRole(authn.Developer, s.handleGetBlueprint))
	mux.Handle("PUT /v1/blueprints/{id}", s.requireRole(authn.Developer, s.handleUpdateBlueprint))
	mux.Handle("DELETE /v1/blueprints/{id}", s.requireRole(authn.Developer, s.handleDeleteBlueprint))
	mux.Handle("GET /v1/blueprints/{id}/code", s.requireRole(authn.Developer, s.handleBlueprintCode))
	mux.Handle("GET /v1/blueprints/{id}/blocks/{block}/delivery", s.requireRole(authn.Developer, s.handleBlueprintDelivery))
	mux.Handle("POST /v1/blueprints/suggest-source", s.requireRole(authn.Developer, s.handleSuggestSource))
	mux.Handle("GET /v1/blueprints/{id}/blocks/{block}/images", s.requireRole(authn.Developer, s.handleBlockImages))
	mux.Handle("POST /v1/blueprints/{id}/blocks/{block}/image", s.requireRole(authn.Developer, s.handleUseBlockImage))
	mux.Handle("POST /v1/blueprints/{id}/plan", s.requireRole(authn.Developer, s.handlePlanBlueprint))
	mux.Handle("GET /v1/blueprints/{id}/plan", s.requireRole(authn.Developer, s.handleGetBlueprintPlan))
	mux.Handle("POST /v1/blueprints/{id}/propose", s.requireRole(authn.Developer, s.handleProposeBlueprint))
	mux.Handle("GET /v1/blueprints/{id}/built", s.requireRole(authn.Developer, s.handleBlueprintBuilt))
	mux.Handle("GET /v1/built", s.requireRole(authn.Developer, s.handleBuilt))
	mux.Handle("GET /v1/onboarding", s.requireRole(authn.Developer, s.handleOnboarding))
	mux.Handle("PUT /v1/onboarding/{step}", s.requireRole(authn.Admin, s.handleSkipOnboarding))
	mux.Handle("GET /v1/templates", s.requireRole(authn.Developer, s.handleListTemplates))
	mux.Handle("GET /v1/templates/{name}/{version}/code", s.requireRole(authn.Developer, s.handleTemplateCode))
	mux.Handle("POST /v1/blueprints/{id}/assist", s.requireRole(authn.Developer, s.handleBlueprintAssist))
	mux.Handle("GET /v1/plugins", s.requireRole(authn.Developer, s.handleGetPlugins))
	mux.Handle("PUT /v1/plugins/settings", s.requireRole(authn.Admin, s.handlePluginSettings))
	// Push rules for build steps (note 043): which repository and branches may push to which ECR repository.
	mux.Handle("GET /v1/build-push-rules", s.requireRole(authn.Admin, s.handleListPushRules))
	mux.Handle("PUT /v1/build-push-rules/{id}", s.requireRole(authn.Admin, s.handlePutPushRule))
	mux.Handle("DELETE /v1/build-push-rules/{id}", s.requireRole(authn.Admin, s.handleDeletePushRule))
	// MCP servers an administrator adds, remote or local (note 042).
	mux.Handle("GET /v1/providers", s.requireRole(authn.Developer, s.handleListProviders))
	mux.Handle("POST /v1/providers", s.requireRole(authn.Admin, s.handleCreateProvider))
	mux.Handle("PUT /v1/providers/{id}", s.requireRole(authn.Admin, s.handleUpdateProvider))
	mux.Handle("DELETE /v1/providers/{id}", s.requireRole(authn.Admin, s.handleDeleteProvider))
	mux.Handle("POST /v1/providers/{id}/test", s.requireRole(authn.Admin, s.handleTestProvider))
	mux.Handle("GET /v1/models", s.requireRole(authn.Developer, s.handleListModels))
	mux.Handle("GET /v1/model-calls", s.requireRole(authn.Developer, s.handleListModelCalls))
	mux.Handle("POST /v1/mcp-servers/{id}/oauth/start", s.requireRole(authn.Admin, s.handleMCPOAuthStart))
	mux.Handle("POST /v1/mcp-servers/{id}/oauth/disconnect", s.requireRole(authn.Admin, s.handleMCPOAuthDisconnect))
	mux.Handle("GET /v1/my-connections", s.requireRole(authn.Developer, s.handleMyConnections))
	mux.Handle("POST /v1/mcp-servers/{id}/oauth/start-mine", s.requireRole(authn.Developer, s.handleMCPOAuthStartMine))
	mux.Handle("POST /v1/mcp-servers/{id}/oauth/disconnect-mine", s.requireRole(authn.Developer, s.handleMCPOAuthDisconnectMine))
	mux.HandleFunc("GET /v1/mcp/oauth/callback", s.handleMCPOAuthCallback)
	mux.Handle("GET /v1/mcp-catalog", s.requireRole(authn.Admin, s.handleMCPCatalog))
	mux.Handle("GET /v1/mcp-servers", s.requireRole(authn.Admin, s.handleListMCPServers))
	mux.Handle("POST /v1/mcp-servers", s.requireRole(authn.Admin, s.handleCreateMCPServer))
	mux.Handle("GET /v1/mcp/config", s.requireRole(authn.Admin, s.handleGetMCPConfig))
	mux.Handle("POST /v1/mcp/config", s.requireRole(authn.Admin, s.handleApplyMCPConfig))
	mux.Handle("POST /v1/mcp/probe", s.requireRole(authn.Admin, s.handleMCPProbe))
	mux.Handle("PUT /v1/mcp-servers/{id}", s.requireRole(authn.Admin, s.handleUpdateMCPServer))
	mux.Handle("DELETE /v1/mcp-servers/{id}", s.requireRole(authn.Admin, s.handleDeleteMCPServer))
	mux.Handle("POST /v1/mcp-servers/{id}/discover", s.requireRole(authn.Admin, s.handleDiscoverMCPServer))
	mux.Handle("PUT /v1/mcp-servers/{id}/tools", s.requireRole(authn.Admin, s.handleMCPServerTools))
	mux.Handle("GET /v1/market/packages", s.requireRole(authn.Developer, s.handleMarketList))
	mux.Handle("POST /v1/market/install", s.requireRole(authn.Admin, s.handleMarketInstall))
	mux.Handle("POST /v1/market/refresh", s.requireRole(authn.Admin, s.handleMarketRefresh))
	mux.Handle("DELETE /v1/market/seen/{id}", s.requireRole(authn.Admin, s.handleMarketForget))
	mux.Handle("DELETE /v1/market/install/{id}", s.requireRole(authn.Admin, s.handleMarketUninstall))
	mux.Handle("POST /v1/ai/agents/{id}/chat", s.requireRole(authn.Developer, s.handleAgentChat))
	mux.Handle("GET /v1/aws/accounts", s.requireRole(authn.Viewer, s.handleListAWSAccounts))
	mux.Handle("POST /v1/aws/accounts", s.requireRole(authn.Admin, s.handleAddAWSAccount))
	mux.Handle("PATCH /v1/aws/accounts/{id}", s.requireRole(authn.Admin, s.handleUpdateAWSAccount))
	mux.Handle("DELETE /v1/aws/accounts/{id}", s.requireRole(authn.Admin, s.handleDeleteAWSAccount))
	mux.Handle("GET /v1/infra/aws/resources", s.requireRole(authn.Viewer, s.handleAWSInventory))
	mux.Handle("GET /v1/infra/aws/services", s.requireRole(authn.Viewer, s.handleAWSServices))
	mux.Handle("GET /v1/infra/aws/alarms", s.requireRole(authn.Viewer, s.handleAWSAlarms))
	mux.Handle("GET /v1/infra/aws/links", s.requireRole(authn.Viewer, s.handleAWSLinks))
	mux.Handle("GET /v1/infra/aws/cost", s.requireRole(authn.Developer, s.handleAWSCost))
	mux.Handle("GET /v1/integrations", s.requireRole(authn.Developer, s.handleListIntegrations))
	mux.Handle("POST /v1/integrations/{id}/checks", s.requireRole(authn.Admin, s.handleTestIntegration)) // not /test: the GitHub and assistant tests already own those paths
	mux.Handle("GET /v1/integrations/{id}/activity", s.requireRole(authn.Admin, s.handleIntegrationActivity))
	mux.Handle("GET /v1/integrations/{id}/policy", s.requireRole(authn.Developer, s.handleGetPolicy))
	mux.Handle("PUT /v1/integrations/{id}/policy", s.requireRole(authn.Admin, s.handlePutPolicy))
	mux.Handle("PUT /v1/integrations/{id}/services", s.requireRole(authn.Admin, s.handlePutServices))
	mux.Handle("GET /v1/integrations/azure", s.requireRole(authn.Developer, s.handleGetAzure))
	mux.Handle("PUT /v1/integrations/azure", s.requireRole(authn.Admin, s.handlePutAzure))
	mux.Handle("GET /v1/infra/azure/resources", s.requireRole(authn.Viewer, s.handleAzureInventory))
	mux.Handle("GET /v1/integrations/gcp", s.requireRole(authn.Developer, s.handleGetGCP))
	mux.Handle("PUT /v1/integrations/gcp", s.requireRole(authn.Admin, s.handlePutGCP))
	mux.Handle("GET /v1/infra/gcp/resources", s.requireRole(authn.Viewer, s.handleGCPInventory))
	mux.Handle("GET /v1/integrations/aws", s.requireRole(authn.Developer, s.handleGetAWSSettings))
	mux.Handle("PUT /v1/integrations/aws", s.requireRole(authn.Admin, s.handlePutAWSSettings))
	mux.Handle("GET /v1/integrations/aws/sso", s.requireRole(authn.Developer, s.handleSSOStatus))
	mux.Handle("POST /v1/integrations/aws/sso/start", s.requireRole(authn.Admin, s.handleSSOStart))
	mux.Handle("POST /v1/integrations/aws/sso/poll", s.requireRole(authn.Admin, s.handleSSOPoll))
	mux.Handle("GET /v1/integrations/aws/sso/accounts", s.requireRole(authn.Admin, s.handleSSOAccounts))
	mux.Handle("GET /v1/integrations/aws/sso/roles", s.requireRole(authn.Admin, s.handleSSORoles))
	mux.Handle("POST /v1/integrations/aws/sso/connect", s.requireRole(authn.Admin, s.handleSSOConnect))
	mux.Handle("DELETE /v1/integrations/aws/sso", s.requireRole(authn.Admin, s.handleSSODisconnect))
	mux.Handle("GET /v1/cloud/catalog", s.requireRole(authn.Developer, s.handleCatalog))
	mux.Handle("GET /v1/cloud/changes", s.requireRole(authn.Viewer, s.handleListChanges))
	mux.Handle("POST /v1/cloud/changes", s.requireRole(authn.Developer, s.handlePropose))
	mux.Handle("GET /v1/cloud/changes/{id}", s.requireRole(authn.Viewer, s.handleGetChange))
	mux.Handle("POST /v1/cloud/changes/{id}/approve", s.requireRole(authn.Admin, s.handleApprove))
	mux.Handle("POST /v1/cloud/changes/{id}/reject", s.requireRole(authn.Admin, s.handleReject))
	mux.Handle("POST /v1/cloud/changes/{id}/cancel", s.requireRole(authn.Developer, s.handleCancelChange))
	mux.Handle("GET /v1/assistant", s.requireRole(authn.Developer, s.handleGetAssistant))
	mux.Handle("POST /v1/assistant/chat", s.requireRole(authn.Developer, s.handleChat))
	mux.Handle("GET /v1/assistant/full-control", s.requireRole(authn.Developer, s.handleGetFullControl))
	mux.Handle("PUT /v1/assistant/full-control", s.requireRole(authn.Admin, s.handlePutFullControl))
	mux.Handle("GET /v1/assistant/harnesses", s.requireRole(authn.Developer, s.handleListHarnesses))
	mux.Handle("POST /v1/assistant/runs", s.requireRole(authn.Developer, s.handleAssistantRun))
	mux.Handle("GET /v1/settings/updates", s.requireRole(authn.Admin, s.handleGetUpdates))
	mux.Handle("PUT /v1/settings/updates", s.requireRole(authn.Admin, s.handlePutUpdates))
	mux.Handle("POST /v1/settings/updates/check", s.requireRole(authn.Admin, s.handleCheckUpdates))
	mux.Handle("POST /v1/settings/updates/apply", s.requireRole(authn.Admin, s.handleApplyUpdate))
	mux.Handle("GET /v1/assistant/host-shell", s.requireRole(authn.Developer, s.handleGetHostShell))
	mux.Handle("PUT /v1/assistant/host-shell", s.requireRole(authn.Admin, s.handlePutHostShell))
	mux.Handle("GET /v1/assistant/runs/active", s.requireRole(authn.Developer, s.handleAssistantRunsActive))
	mux.Handle("GET /v1/assistant/runs/{conv}/stream", s.requireRole(authn.Developer, s.handleAssistantRunStream))
	mux.Handle("POST /v1/assistant/runs/{conv}/stop", s.requireRole(authn.Developer, s.handleAssistantRunStop))
	mux.Handle("GET /v1/assistant/conversations", s.requireRole(authn.Developer, s.handleListConversations))
	mux.Handle("DELETE /v1/assistant/conversations", s.requireRole(authn.Developer, s.handleDeleteConversations))
	mux.Handle("GET /v1/assistant/conversations/{id}", s.requireRole(authn.Developer, s.handleGetConversation))
	mux.Handle("PATCH /v1/assistant/conversations/{id}", s.requireRole(authn.Developer, s.handleRenameConversation))
	mux.Handle("DELETE /v1/assistant/conversations/{id}", s.requireRole(authn.Developer, s.handleDeleteConversation))
	mux.Handle("POST /v1/assistant/actions/{id}/confirm", s.requireRole(authn.Developer, s.handleConfirmAction))
	mux.Handle("GET /v1/assistant/actions/{id}/run", s.requireRole(authn.Developer, s.handleActionRun))
	mux.Handle("POST /v1/assistant/actions/{id}/dismiss", s.requireRole(authn.Developer, s.handleDismissAction))
	mux.Handle("GET /v1/assistant/memory", s.requireRole(authn.Developer, s.handleGetMemory))
	mux.Handle("POST /v1/assistant/memory", s.requireRole(authn.Developer, s.handleAddNote))
	mux.Handle("DELETE /v1/assistant/memory", s.requireRole(authn.Developer, s.handleForgetMe))
	mux.Handle("GET /v1/assistant/memory/graph", s.requireRole(authn.Developer, s.handleMemoryGraph))
	mux.Handle("GET /v1/assistant/memory/files", s.requireRole(authn.Developer, s.handleListMemFiles))
	mux.Handle("PUT /v1/assistant/memory/files", s.requireRole(authn.Developer, s.handlePutMemFile))
	mux.Handle("DELETE /v1/assistant/memory/files", s.requireRole(authn.Developer, s.handleDeleteMemFile))
	mux.Handle("PUT /v1/assistant/memory/settings", s.requireRole(authn.Admin, s.handlePutMemorySettings))
	mux.Handle("PUT /v1/assistant/memory/{id}", s.requireRole(authn.Developer, s.handleUpdateNote))
	mux.Handle("POST /v1/assistant/memory/{id}/approve", s.requireRole(authn.Developer, s.handleApproveNote))
	mux.Handle("DELETE /v1/assistant/memory/{id}", s.requireRole(authn.Developer, s.handleDeleteNote))
	mux.Handle("POST /v1/assistant/approvals/{id}", s.requireRole(authn.Developer, s.handleAssistantApproval))
	mux.Handle("POST /v1/assistant/questions/{id}", s.requireRole(authn.Developer, s.handleAssistantQuestion))
	mux.Handle("GET /v1/assistant/sandbox", s.requireRole(authn.Developer, s.handleGetSandbox))
	mux.Handle("GET /v1/settings/step-capabilities", s.requireRole(authn.Developer, s.handleGetStepCaps))
	mux.Handle("PUT /v1/settings/step-capabilities", s.requireRole(authn.Admin, s.handlePutStepCaps))
	mux.Handle("GET /v1/settings/alarm-intake", s.requireRole(authn.Developer, s.handleGetAlarmIntake))
	mux.Handle("PUT /v1/settings/alarm-intake", s.requireRole(authn.Admin, s.handlePutAlarmIntake))
	mux.Handle("POST /v1/settings/alarm-intake/test", s.requireRole(authn.Admin, s.handleTestAlarmIntake))
	mux.Handle("GET /v1/assistant/files", s.requireRole(authn.Developer, s.handleSandboxFiles))
	mux.Handle("GET /v1/assistant/engines", s.requireRole(authn.Admin, s.handleListEngines))
	mux.Handle("POST /v1/assistant/engines/{harness}/install", s.requireRole(authn.Admin, s.handleInstallEngine))
	mux.Handle("PUT /v1/assistant/sandbox", s.requireRole(authn.Admin, s.handlePutSandbox))
	mux.Handle("POST /v1/assistant/sandbox/reset", s.requireRole(authn.Developer, s.handleResetSandbox))
	mux.Handle("GET /v1/assistant/autopilot", s.requireRole(authn.Developer, s.handleGetAutopilot))
	mux.Handle("PUT /v1/assistant/autopilot", s.requireRole(authn.Admin, s.handlePutAutopilot))
	mux.Handle("POST /v1/assistant/autopilot/start", s.requireRole(authn.Developer, s.handleStartAutopilot))
	mux.Handle("POST /v1/assistant/autopilot/stop", s.requireRole(authn.Developer, s.handleStopAutopilot))
	mux.Handle("GET /v1/assistant/permissions", s.requireRole(authn.Developer, s.handleGetPermissions))
	mux.Handle("POST /v1/assistant/permissions/rules", s.requireRole(authn.Developer, s.handleAddPermissionRule))
	mux.Handle("DELETE /v1/assistant/permissions/rules/{id}", s.requireRole(authn.Developer, s.handleDeletePermissionRule))
	mux.Handle("PUT /v1/assistant/permissions/accounts/{id}", s.requireRole(authn.Admin, s.handlePutPermissionAccount))
	mux.Handle("PUT /v1/assistant/permissions/accounts/{id}/open", s.requireRole(authn.Admin, s.handlePutAccountOpen))
	mux.Handle("GET /v1/integrations/aws/mcp", s.requireRole(authn.Admin, s.handleGetAWSMCP))
	mux.Handle("PUT /v1/integrations/aws/mcp", s.requireRole(authn.Admin, s.handlePutAWSMCP))
	mux.Handle("GET /v1/ai/proposals", s.requireRole(authn.Viewer, s.handleListProposals))
	mux.Handle("GET /v1/ai/proposals/{id}", s.requireRole(authn.Viewer, s.handleGetProposal))
	mux.Handle("POST /v1/ai/proposals/{id}/approve", s.requireRole(authn.Admin, s.handleApproveProposal))
	mux.Handle("POST /v1/ai/proposals/{id}/reject", s.requireRole(authn.Admin, s.handleDecideProposal(true)))
	mux.Handle("POST /v1/ai/proposals/{id}/cancel", s.requireRole(authn.Developer, s.handleDecideProposal(false)))
	mux.Handle("PUT /v1/integrations/assistant", s.requireRole(authn.Admin, s.handlePutAssistant))
	mux.Handle("POST /v1/integrations/assistant/test", s.requireRole(authn.Admin, s.handleTestAssistant))
	mux.Handle("GET /v1/actions/repos", s.requireRole(authn.Developer, s.handleActionsRepos))
	mux.Handle("GET /v1/actions/workflows", s.requireRole(authn.Developer, s.handleActionsWorkflows))
	mux.Handle("GET /v1/actions/runs", s.requireRole(authn.Developer, s.handleActionsRuns))
	mux.Handle("GET /v1/actions/runs/{id}", s.requireRole(authn.Developer, s.handleActionsRun))
	mux.Handle("GET /v1/actions/jobs/{id}/logs", s.requireRole(authn.Developer, s.handleActionsLogs))
	mux.Handle("POST /v1/actions/dispatch", s.requireRole(authn.Developer, s.handleActionsDispatch))
	mux.Handle("POST /v1/actions/runs/{id}/cancel", s.requireRole(authn.Developer, s.handleActionsRunAction("cancel")))
	mux.Handle("POST /v1/actions/runs/{id}/rerun", s.requireRole(authn.Developer, s.handleActionsRunAction("rerun")))
	mux.Handle("GET /v1/secrets", s.requireRole(authn.Developer, s.handleListSecrets))
	mux.Handle("PUT /v1/secrets/{name}", s.requireRole(authn.Admin, s.handlePutSecret))
	mux.Handle("DELETE /v1/secrets/{name}", s.requireRole(authn.Admin, s.handleDeleteSecret))
	// No bearer token: GitHub cannot send one. The HMAC signature is the authentication. The
	// route always exists; it answers 404 until the integration is configured.
	mux.HandleFunc("POST /webhooks/github", s.handleGitHubWebhook)
	mux.HandleFunc("POST /hooks/workflows/{id}", s.handleWorkflowHook)
	mux.Handle("GET /v1/integrations/github", s.requireRole(authn.Developer, s.handleGetGitHub))
	mux.Handle("PUT /v1/integrations/github", s.requireRole(authn.Admin, s.handlePutGitHub))
	mux.Handle("DELETE /v1/integrations/github", s.requireRole(authn.Admin, s.handleDeleteGitHub))
	mux.Handle("POST /v1/integrations/github/app/start", s.requireRole(authn.Admin, s.handleGHAppStart))
	mux.Handle("GET /v1/integrations/github/app/launch", s.requireRole(authn.Admin, s.handleGHAppLaunch))
	mux.HandleFunc("GET /v1/integrations/github/app/callback", s.handleGHAppCallback)
	mux.Handle("GET /v1/integrations/github/app/installations", s.requireRole(authn.Admin, s.handleGHAppInstallations))
	mux.Handle("GET /v1/integrations/github/app/repos", s.requireRole(authn.Admin, s.handleGHAppRepos))
	mux.Handle("POST /v1/integrations/github/app/install", s.requireRole(authn.Admin, s.handleGHAppInstall))
	mux.Handle("POST /v1/integrations/github/test", s.requireRole(authn.Admin, s.handleTestGitHub))
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, ErrorJSON{Error: msg})
}

func (s *Server) internalError(w http.ResponseWriter, what string, err error) {
	s.log.Error(what, "err", err)
	writeError(w, http.StatusInternalServerError, "internal error: "+what)
}

// handleSubmit accepts multipart/form-data with a "pipeline" field (YAML) and an optional
// "source" file (tar.gz of the workspace).
func (s *Server) handleSubmit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxSourceBytes+maxPipelineBytes+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "expected multipart/form-data with a pipeline field: "+err.Error())
		return
	}

	var yamlText string
	var haveYAML bool
	var archive string // path of the uploaded archive in scratch space
	defer func() {
		if archive != "" {
			os.Remove(archive)
		}
	}()
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			s.badBody(w, err)
			return
		}
		switch part.FormName() {
		case "pipeline":
			b, err := io.ReadAll(io.LimitReader(part, maxPipelineBytes+1))
			if err != nil {
				s.badBody(w, err)
				return
			}
			if len(b) > maxPipelineBytes {
				writeError(w, http.StatusRequestEntityTooLarge, "pipeline is larger than 1 MiB")
				return
			}
			yamlText, haveYAML = string(b), true
		case "source":
			if archive, err = s.saveUpload(part); err != nil {
				s.badBody(w, err)
				return
			}
		}
	}
	if !haveYAML {
		writeError(w, http.StatusBadRequest, `missing "pipeline" field`)
		return
	}

	var unpack func(ws string) error
	if archive != "" {
		unpack = func(ws string) error {
			f, err := os.Open(archive)
			if err != nil {
				return err
			}
			defer f.Close()
			return ExtractTarGz(f, ws, s.cfg.MaxSourceBytes)
		}
	}
	run, steps, apiErr := s.enqueue(r.Context(), yamlText, store.TriggerAPI, unpack, nil)
	if apiErr != nil {
		apiErr.write(w)
		return
	}
	p := principalFrom(r.Context())
	s.recordRunMeta(r.Context(), run.ID, runMeta{Actor: p.Name})
	s.auditReq(r, "run.start", "run/"+run.ID, run.PipelineName+" via API", true)
	w.Header().Set("Location", "/v1/runs/"+run.ID)
	writeJSON(w, http.StatusAccepted, s.decorate(r.Context(), runDetail(run, steps)))
}

// apiError is a failure that maps to an HTTP response.
type apiError struct {
	status int
	body   ErrorJSON
}

func (e *apiError) write(w http.ResponseWriter) { writeJSON(w, e.status, e.body) }

func badRequest(msg string) *apiError {
	return &apiError{http.StatusBadRequest, ErrorJSON{Error: msg}}
}

// validationProblems turns a pipeline load or plan error into an API error body.
func validationProblems(err error) *apiError {
	var ve *pipeline.ValidationError
	if errors.As(err, &ve) {
		body := ErrorJSON{Error: "invalid pipeline"}
		for _, fe := range ve.Errors {
			body.Problems = append(body.Problems, ProblemJSON{Path: fe.Path, Msg: fe.Msg})
		}
		return &apiError{http.StatusBadRequest, body}
	}
	return badRequest(err.Error())
}

// enqueue validates a pipeline, prepares its workspace and queues a run. unpack, if set,
// fills the workspace (an uploaded archive); it runs before any run exists, so a bad archive
// creates nothing.
func (s *Server) enqueue(ctx context.Context, yamlText string, trigger store.Trigger, unpack func(ws string) error, src *SourceRef) (store.Run, []store.Step, *apiError) {
	internal := func(what string, err error) (store.Run, []store.Step, *apiError) {
		s.log.Error(what, "err", err)
		return store.Run{}, nil, &apiError{http.StatusInternalServerError, ErrorJSON{Error: "internal error: " + what}}
	}
	p, err := pipeline.Load(strings.NewReader(yamlText))
	if err == nil {
		_, err = pipeline.Plan(p)
	}
	if err != nil {
		return store.Run{}, nil, validationProblems(err)
	}

	// Unpack into scratch space first so a bad archive creates no run.
	ws, err := os.MkdirTemp(filepath.Join(s.cfg.DataDir, "tmp"), "ws-")
	if err != nil {
		return internal("preparing workspace", err)
	}
	committed := false
	defer func() {
		if !committed {
			os.RemoveAll(ws)
		}
	}()
	if unpack != nil {
		err := unpack(ws)
		if errors.Is(err, ErrBadArchive) {
			return store.Run{}, nil, badRequest(err.Error())
		}
		if errors.Is(err, errSourceDownload) {
			return store.Run{}, nil, &apiError{http.StatusBadGateway, ErrorJSON{Error: err.Error()}}
		}
		if err != nil {
			return internal("unpacking source", err)
		}
	}

	stepIDs := make([]string, len(p.Steps))
	for i, st := range p.Steps {
		stepIDs[i] = st.ID
	}
	want := store.Run{PipelineName: p.Name, PipelineYAML: yamlText, Trigger: trigger}
	if src != nil {
		want.SourceRepo, want.SourceRef, want.SourceSHA = src.Repo, src.Ref, src.SHA
	}
	run, err := s.cfg.Store.CreateRun(ctx, want, stepIDs)
	if err != nil {
		return internal("creating run", err)
	}
	if err := os.Rename(ws, s.workspace(run.ID)); err != nil {
		s.failQueued(run.ID, "could not place workspace")
		return internal("placing workspace", err)
	}
	committed = true

	select {
	case s.wake <- struct{}{}:
	default:
	}
	got, steps, err := s.cfg.Store.GetRun(ctx, run.ID)
	if err != nil {
		return internal("reading run", err)
	}
	return got, steps, nil
}

// saveUpload copies the source part to scratch space, enforcing the size limit.
func (s *Server) saveUpload(part *multipart.Part) (string, error) {
	f, err := os.CreateTemp(filepath.Join(s.cfg.DataDir, "tmp"), "upload-*.tar.gz")
	if err != nil {
		return "", err
	}
	n, err := io.Copy(f, io.LimitReader(part, s.cfg.MaxSourceBytes+1))
	cerr := f.Close()
	switch {
	case err != nil:
		os.Remove(f.Name())
		return "", err
	case cerr != nil:
		os.Remove(f.Name())
		return "", cerr
	case n > s.cfg.MaxSourceBytes:
		os.Remove(f.Name())
		return "", errTooLarge
	}
	return f.Name(), nil
}

var errTooLarge = errors.New("source archive is larger than the server's limit")

func (s *Server) badBody(w http.ResponseWriter, err error) {
	var maxErr *http.MaxBytesError
	if errors.Is(err, errTooLarge) || errors.As(err, &maxErr) {
		writeError(w, http.StatusRequestEntityTooLarge, "request body is larger than the server's limit")
		return
	}
	writeError(w, http.StatusBadRequest, "reading request body: "+err.Error())
}

// failQueued is best effort: it cancels a run whose workspace could not be placed.
func (s *Server) failQueued(id, reason string) {
	if _, err := s.cfg.Store.UpdateRun(context.WithoutCancel(context.Background()), id, store.RunUpdate{Status: store.RunCanceled, Reason: reason}); err != nil {
		s.log.Error("canceling run after failed setup", "run", id, "err", err)
	}
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	opts := store.ListOptions{Before: r.URL.Query().Get("before")}
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		opts.Limit = n
	}
	name := r.URL.Query().Get("pipeline")
	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	var runs []store.Run
	var err error
	if name == "" {
		runs, err = s.cfg.Store.ListRuns(r.Context(), opts)
	} else {
		// Filtering a page after it was cut left short pages and a cursor that skipped runs. Read pages until this
		// pipeline has a full page of its own runs (or the history ends), and continue after the last one returned.
		cursor := opts.Before
		for pages := 0; len(runs) < limit && pages < 100; pages++ {
			var page []store.Run
			page, err = s.cfg.Store.ListRuns(r.Context(), store.ListOptions{Limit: 200, Before: cursor})
			if err != nil {
				break
			}
			for _, run := range page {
				if run.PipelineName == name && len(runs) < limit {
					runs = append(runs, run)
				}
			}
			if len(page) < 200 {
				break
			}
			cursor = page[len(page)-1].ID
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusBadRequest, "unknown before cursor")
		return
	}
	if err != nil {
		s.internalError(w, "listing runs", err)
		return
	}
	out := ListJSON{Runs: make([]RunJSON, len(runs))}
	for i, run := range runs {
		out.Runs[i] = s.decorate(r.Context(), runJSON(run, nil))
	}
	if len(runs) > 0 && len(runs) >= limit {
		out.NextBefore = runs[len(runs)-1].ID
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGet(w http.ResponseWriter, r *http.Request) {
	run, steps, err := s.cfg.Store.GetRun(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such run")
		return
	}
	if err != nil {
		s.internalError(w, "reading run", err)
		return
	}
	writeJSON(w, http.StatusOK, s.decorate(r.Context(), runDetail(run, steps)))
}

// handleCancel is idempotent: canceling a finished run returns it unchanged.
func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	run, steps, err := s.cfg.Store.GetRun(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such run")
		return
	}
	if err != nil {
		s.internalError(w, "reading run", err)
		return
	}
	status := http.StatusOK
	switch {
	case run.Status.Terminal():
	case run.Status == store.RunQueued:
		_, err := s.cfg.Store.UpdateRun(r.Context(), id, store.RunUpdate{Status: store.RunCanceled, Reason: "canceled by user"})
		switch {
		case err == nil:
			for _, st := range steps {
				s.cfg.Store.UpdateStep(r.Context(), id, st.StepID, store.StepUpdate{Status: store.StepCanceled})
			}
			s.reportFinished(run, store.RunCanceled, "canceled by user")
		case errors.Is(err, store.ErrInvalidTransition):
			// A worker claimed it just now; cancel it as a running run.
			s.requestCancel(id)
			status = http.StatusAccepted
		default:
			s.internalError(w, "canceling run", err)
			return
		}
	default:
		s.requestCancel(id)
		status = http.StatusAccepted
	}
	run, steps, err = s.cfg.Store.GetRun(r.Context(), id)
	if err != nil {
		s.internalError(w, "reading run", err)
		return
	}
	writeJSON(w, status, runDetail(run, steps))
}

// handleLogs returns the step's stored log as plain text, or streams it live as
// Server-Sent Events when the client asks for text/event-stream.
func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	runID, stepID := r.PathValue("id"), r.PathValue("step")
	if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		s.streamLogs(w, r, runID, stepID)
		return
	}
	var after int64
	wrote := false
	for {
		chunks, err := s.cfg.Store.ReadLog(r.Context(), runID, stepID, after, 500)
		if errors.Is(err, store.ErrNotFound) && !wrote {
			writeError(w, http.StatusNotFound, "no such run or step")
			return
		}
		if err != nil {
			if !wrote {
				s.internalError(w, "reading log", err)
			}
			return
		}
		if !wrote {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			wrote = true
		}
		if len(chunks) == 0 {
			return
		}
		for _, c := range chunks {
			w.Write(c.Data)
			after = c.Seq
		}
	}
}

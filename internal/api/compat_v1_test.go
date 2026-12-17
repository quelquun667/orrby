package api

import (
	"encoding"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/archive"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/checkup"
	"github.com/quelquun667/orrby/internal/directory"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/setup"
)

// From 1.0, /api/v1 only adds (docs/compatibility.md): no field removed,
// renamed or given another type, no route removed, no error code dropped.
// TestAPIV1Compat compares what the code serves with the snapshot
// testdata/api-v1.txt, one fact per line:
//
//	route GET /api/v1/auth/me
//	GET /api/v1/auth/me response .user.id number
//	POST /api/v1/auth/login request .username string
//	map login twoFactor.token     (a key of a map the handler writes)
//	error not_found               (a code written by internal/api)
//
// A line of the snapshot the code no longer gives fails the test; a new
// line passes, and -update records it. The shapes come from the Go types
// listed in apiV1Routes, read by reflection with their json tags; the
// routes from chi.Walk on the real router; the map keys and the error
// codes from the source of this package.
//
// What it cannot see: a handler that starts writing another type than the
// one listed (keep apiV1Routes next to the handler's writeJSON), the value
// type of a key in a map literal (listed in obj, not read from the
// handler), a code written by another package or through a variable, and
// what a route answers in which case.
var updateAPIV1 = flag.Bool("update", false, "rewrite testdata/api-v1.txt (TestAPIV1Compat)")

const apiV1Snapshot = "testdata/api-v1.txt"

// obj is a JSON object a handler writes as a Go map literal: each key and
// the Go type of its value (a reflect.Type, or another obj).
type obj map[string]any

// v1Route is what a route reads and writes: Go types (reflect.Type) or obj.
// A route that answers with no body or with a file lists nothing.
type v1Route struct{ req, resp []any }

func typ[T any]() reflect.Type { return reflect.TypeFor[T]() }

// apiV1Routes lists every route of /api/v1 (as chi.Walk names it, "*" for
// a route that takes every method) with the types of its JSON bodies.
// TestAPIV1RoutesAreListed fails when a route is missing from it, or when
// it names a route that is gone.
var apiV1Routes = map[string]v1Route{
	"POST /account/password":   {req: []any{typ[changePasswordRequest]()}},
	"GET /account/export":      {},
	"POST /account/import":     {req: []any{typ[importRequest]()}, resp: []any{typ[importStartedJSON](), typ[importReportJSON]()}},
	"POST /account/export":     {req: []any{typ[exportPassphraseRequest]()}},
	"GET /account/sso":         {resp: []any{typ[accountSSOJSON]()}},
	"POST /account/sso/link":   {req: []any{typ[ssoLinkRequest]()}, resp: []any{obj{"url": typ[string]()}}},
	"POST /account/sso/unlink": {req: []any{typ[ssoLinkRequest]()}},
	"POST /account/tokens": {req: []any{typ[createAPITokenRequest]()},
		resp: []any{obj{"token": typ[apiTokenJSON](), "secret": typ[string]()}}},
	"GET /account/tokens":         {resp: []any{obj{"tokens": typ[[]apiTokenJSON]()}}},
	"DELETE /account/tokens/{id}": {},
	"* /addons/{id}/*":            {}, // each addon's own API: docs/compatibility.md

	"GET /admin/about":                      {resp: []any{typ[adminAboutJSON]()}},
	"GET /admin/addons":                     {resp: []any{typ[adminAddonsJSON]()}},
	"POST /admin/addons/apply":              {req: []any{typ[applyAddonsJSON]()}, resp: []any{typ[adminAddonsJSON]()}},
	"GET /admin/addons/{id}/impact":         {resp: []any{typ[AddonImpact]()}},
	"GET /admin/addons/{id}/access":         {resp: []any{typ[addonAccessResponseJSON]()}},
	"PUT /admin/addons/{id}/access":         {req: []any{typ[addonAccessRequestJSON]()}, resp: []any{typ[addonAccessResponseJSON]()}},
	"GET /admin/addons/{id}/access/preview": {resp: []any{typ[addonAccessPreviewJSON]()}},
	"GET /admin/addons/{id}/settings":       {resp: []any{typ[addonSettingsJSON]()}},
	// The body is the addon's own settings (docs/addons.md).
	"PUT /admin/addons/{id}/settings": {resp: []any{typ[addonSettingsJSON]()}},
	"GET /admin/audit":                {resp: []any{obj{"events": typ[[]auditEventJSON](), "nextBefore": typ[*int64]()}}},
	"GET /admin/audit.csv":            {},
	"GET /admin/audit/settings":       {resp: []any{typ[auditSettingsJSON]()}},
	"PATCH /admin/audit/settings": {req: []any{obj{"retentionDays": typ[json.RawMessage]()}},
		resp: []any{typ[auditSettingsJSON]()}},
	"POST /admin/checkup":                         {resp: []any{typ[checkup.Report]()}},
	"GET /admin/directory/conflicts":              {resp: []any{obj{"conflicts": typ[[]directoryConflictJSON]()}}},
	"POST /admin/directory/conflicts/{id}/ignore": {},
	"POST /admin/directory/conflicts/{id}/link":   {req: []any{typ[linkConflictRequest]()}},
	"POST /admin/directory/conflicts/{id}/rename": {req: []any{typ[renameConflictRequest]()}},
	"GET /admin/directory/sync/held":              {resp: []any{obj{"held": obj{"heldAt": typ[string](), "report": typ[syncReportJSON]()}}}},
	"POST /admin/directory/sync/held/apply":       {req: []any{typ[applyHeldRequest]()}, resp: []any{obj{"report": typ[syncReportJSON]()}}},
	"GET /admin/file-types":                       {resp: []any{obj{"rules": typ[[]fileTypeRuleJSON](), "refused30d": typ[int64]()}}},
	"PUT /admin/file-types": {req: []any{obj{"rules": typ[[]fileTypeRuleInput]()}},
		resp: []any{obj{"rules": typ[[]fileTypeRuleJSON](), "refused30d": typ[int64]()}}},
	"GET /admin/groups":                 {resp: []any{obj{"groups": typ[[]groupJSON]()}}},
	"POST /admin/groups":                {req: []any{typ[groupRequest]()}, resp: []any{typ[groupDetailJSON]()}},
	"GET /admin/groups/{id}":            {resp: []any{typ[groupDetailJSON]()}},
	"PATCH /admin/groups/{id}":          {req: []any{typ[groupRequest]()}, resp: []any{typ[groupDetailJSON]()}},
	"DELETE /admin/groups/{id}":         {},
	"GET /admin/links":                  {resp: []any{obj{"links": typ[[]shareLinkJSON](), "cursor": typ[*string]()}}},
	"POST /admin/links/{id}/disable":    {},
	"GET /admin/overview":               {resp: []any{typ[overviewJSON]()}},
	"GET /admin/backup":                 {resp: []any{typ[backupStateJSON]()}},
	"POST /admin/backup":                {req: []any{typ[exportPassphraseRequest]()}},
	"PUT /admin/backup/schedule":        {req: []any{typ[backupScheduleRequest]()}, resp: []any{typ[backupStateJSON]()}},
	"POST /admin/backup/run":            {resp: []any{typ[backupStateJSON]()}},
	"GET /admin/backup/archives/{name}": {},
	"PUT /admin/backup/offsite":         {req: []any{typ[offsiteRequest]()}, resp: []any{typ[backupStateJSON]()}},
	"POST /admin/backup/offsite/run":    {resp: []any{typ[backupStateJSON]()}},
	"GET /admin/password-rules":         {resp: []any{typ[adminPasswordRules]()}},
	"PATCH /admin/password-rules":       {req: []any{typ[patchPasswordRulesRequest]()}, resp: []any{typ[adminPasswordRules]()}},
	// PATCH bodies read field by field (json.RawMessage): the fields are
	// those of the answer.
	"GET /admin/quotas":                      {resp: []any{typ[quotaDefaultsJSON]()}},
	"PATCH /admin/quotas":                    {req: []any{typ[map[string]json.RawMessage]()}, resp: []any{typ[quotaDefaultsJSON]()}},
	"GET /admin/settings":                    {resp: []any{typ[adminSettingsJSON]()}},
	"PATCH /admin/settings":                  {req: []any{typ[map[string]json.RawMessage]()}, resp: []any{typ[adminSettingsJSON]()}},
	"PUT /admin/base-url":                    {req: []any{typ[baseURLRequest]()}, resp: []any{typ[baseURLJSON]()}},
	"GET /admin/spaces":                      {resp: []any{obj{"spaces": typ[[]teamSpaceJSON]()}}},
	"POST /admin/spaces":                     {req: []any{typ[teamSpaceRequest]()}, resp: []any{typ[teamSpaceJSON]()}},
	"PATCH /admin/spaces/{id}":               {req: []any{typ[teamSpaceRequest]()}, resp: []any{typ[teamSpaceJSON]()}},
	"DELETE /admin/spaces/{id}":              {req: []any{obj{"confirmName": typ[string]()}}},
	"POST /admin/spaces/{id}/restore":        {resp: []any{typ[teamSpaceJSON]()}},
	"GET /admin/storage":                     {resp: []any{typ[adminStorageResponse]()}},
	"POST /admin/storage/mounts":             {req: []any{typ[addMountRequest]()}, resp: []any{typ[mountResponse]()}},
	"PATCH /admin/storage/mounts/{id}":       {req: []any{typ[updateMountRequest]()}, resp: []any{typ[mountResponse]()}},
	"DELETE /admin/storage/mounts/{id}":      {req: []any{typ[removeMountRequest]()}},
	"POST /admin/storage/mounts/{id}/rescan": {req: []any{typ[rescanRequest]()}, resp: []any{typ[mountResponse]()}},
	"PUT /admin/storage/s3/keys":             {req: []any{typ[s3KeysRequest]()}, resp: []any{typ[s3KeysResponse]()}},
	"POST /admin/storage/encryption/check":   {resp: []any{typ[filesEncryptionCheckJSON]()}},
	"POST /admin/storage/encryption/key":     {resp: []any{typ[RecoveryKeyFile]()}},
	"POST /admin/storage/encryption/start":   {req: []any{typ[filesEncryptionStartRequest]()}, resp: []any{obj{"encryption": typ[*filesEncryptionJSON]()}}},
	"POST /admin/storage/encryption/disable": {req: []any{typ[moveConfirmRequest]()}, resp: []any{obj{"encryption": typ[*filesEncryptionJSON]()}}},
	"POST /admin/storage/encryption/pause":   {resp: []any{obj{"encryption": typ[*filesEncryptionJSON]()}}},
	"POST /admin/storage/encryption/resume":  {resp: []any{obj{"encryption": typ[*filesEncryptionJSON]()}}},
	"POST /admin/storage/encryption/retry":   {resp: []any{obj{"encryption": typ[*filesEncryptionJSON]()}}},
	"POST /admin/storage/encryption/approve": {req: []any{obj{"problems": typ[*int64]()}}, resp: []any{obj{"encryption": typ[*filesEncryptionJSON]()}}},
	"GET /admin/storage/encryption/problems": {resp: []any{obj{"problems": typ[[]filesCryptProblemJSON](), "next": typ[string]()}}},
	"POST /admin/storage/vault/reset":        {req: []any{typ[vaultResetRequest]()}, resp: []any{typ[adminStorageResponse]()}},
	"GET /admin/storage/move":                {resp: []any{typ[storageMoveResponse]()}},
	"POST /admin/storage/move/check":         {req: []any{typ[storageMoveTargetRequest]()}, resp: []any{typ[storageMoveCheckJSON]()}},
	"POST /admin/storage/move":               {req: []any{typ[storageMoveTargetRequest]()}, resp: []any{obj{"move": typ[*storageMoveJSON]()}}},
	"POST /admin/storage/move/pause":         {resp: []any{obj{"move": typ[*storageMoveJSON]()}}},
	"POST /admin/storage/move/resume":        {resp: []any{obj{"move": typ[*storageMoveJSON]()}}},
	"POST /admin/storage/move/retry":         {resp: []any{obj{"move": typ[*storageMoveJSON]()}}},
	"POST /admin/storage/move/cancel":        {req: []any{typ[moveConfirmRequest]()}, resp: []any{obj{"move": typ[*storageMoveJSON]()}}},
	"POST /admin/storage/move/approve":       {req: []any{obj{"problems": typ[*int64]()}}, resp: []any{obj{"move": typ[*storageMoveJSON]()}}},
	"GET /admin/storage/move/problems":       {resp: []any{obj{"problems": typ[[]moveProblemJSON](), "next": typ[string]()}}},
	"POST /admin/storage/old/erase":          {req: []any{typ[moveConfirmRequest]()}, resp: []any{obj{"move": typ[*storageMoveJSON]()}}},
	"POST /admin/storage/old/forget":         {req: []any{typ[moveConfirmRequest]()}, resp: []any{typ[storageMoveResponse]()}},
	"POST /admin/storage/old/remind-later":   {resp: []any{obj{"old": typ[*oldStorageJSON]()}}},
	"GET /admin/tokens":                      {resp: []any{obj{"tokens": typ[[]adminAPITokenJSON]()}}},
	"DELETE /admin/tokens/{id}":              {},
	"GET /admin/users":                       {resp: []any{obj{"users": typ[[]userJSON]()}}},
	"POST /admin/users":                      {req: []any{typ[createUserRequest]()}, resp: []any{obj{"user": typ[userJSON]()}}},
	"PATCH /admin/users/{id}":                {req: []any{typ[updateUserRequest]()}, resp: []any{obj{"user": typ[userJSON]()}}},
	"DELETE /admin/users/{id}":               {},
	"GET /admin/users/{id}/access":           {resp: []any{obj{"items": typ[[]userAccessItemJSON]()}}},
	"GET /admin/users/{id}/addons":           {resp: []any{typ[userAddonsJSON]()}},
	"GET /admin/users/{id}/shares":           {resp: []any{typ[userSharesJSON]()}},

	"GET /auth/2fa": {resp: []any{obj{"enabled": typ[bool](), "available": typ[bool](),
		"enabledAt": typ[string](), "recoveryCodesLeft": typ[int64]()}}},
	"POST /auth/2fa/disable":        {req: []any{typ[disableRequest]()}},
	"POST /auth/2fa/enable":         {req: []any{typ[codeRequest]()}, resp: []any{obj{"recoveryCodes": typ[[]string]()}}},
	"POST /auth/2fa/recovery-codes": {req: []any{typ[disableRequest]()}, resp: []any{obj{"recoveryCodes": typ[[]string]()}}},
	"POST /auth/2fa/setup": {req: []any{typ[passwordRequest]()},
		resp: []any{obj{"secret": typ[string](), "uri": typ[string](), "qr": typ[string]()}}},
	"POST /auth/login": {req: []any{typ[loginRequest]()}, resp: []any{obj{"user": typ[userJSON](),
		"twoFactor": obj{"token": typ[string](), "expiresIn": typ[int]()}}}},
	"POST /auth/login/2fa":     {req: []any{typ[loginCodeRequest]()}, resp: []any{obj{"user": typ[userJSON]()}}},
	"POST /auth/logout":        {},
	"GET /auth/me":             {resp: []any{typ[meJSON]()}},
	"POST /auth/confirm":       {req: []any{typ[confirmRequest]()}},
	"POST /auth/confirm/sso":   {req: []any{typ[confirmSSORequest]()}, resp: []any{obj{"url": typ[string]()}}},
	"GET /auth/password-rules": {resp: []any{typ[auth.PasswordRules]()}},
	"GET /auth/sso":            {resp: []any{typ[directory.PublicSSO]()}},
	"GET /auth/sso/callback":   {}, // redirects
	"GET /auth/sso/start":      {}, // redirects

	"GET /favorites":             {resp: []any{typ[favoritesResponse]()}},
	"PUT /favorites/{nodeId}":    {},
	"DELETE /favorites/{nodeId}": {},
	"GET /home":                  {resp: []any{typ[homeResponse]()}},
	"PUT /home/layout":           {req: []any{typ[map[string]json.RawMessage]()}, resp: []any{typ[homeLayoutJSON]()}},

	"GET /links": {resp: []any{obj{"links": typ[[]shareLinkJSON](), "cursor": typ[*string]()}}},
	"POST /links": {req: []any{typ[createLinkRequest]()},
		resp: []any{obj{"link": typ[shareLinkJSON](), "url": typ[string]()}}},
	"PATCH /links/{id}":        {req: []any{typ[linkOptionsJSON]()}, resp: []any{typ[shareLinkJSON]()}},
	"POST /links/{id}/disable": {},
	"GET /links/{id}/received": {resp: []any{obj{"files": typ[[]receivedFileJSON](), "cursor": typ[*string]()}}},
	"GET /links/{id}/url":      {resp: []any{obj{"url": typ[string]()}}},

	"POST /nodes":                    {req: []any{typ[createFolderRequest]()}, resp: []any{typ[nodeBody]()}},
	"GET /nodes/{id}":                {resp: []any{typ[nodeResponse]()}},
	"POST /nodes/copy":               {req: []any{typ[copyRequest]()}, resp: []any{obj{"nodes": typ[[]nodeJSON]()}, obj{"task": typ[taskJSON]()}}},
	"PATCH /nodes/{id}":              {req: []any{typ[updateNodeRequest]()}, resp: []any{typ[nodeBody]()}},
	"DELETE /nodes/{id}":             {},
	"GET /nodes/{id}/access":         {resp: []any{typ[nodeAccessJSON](), typ[ownAccessJSON]()}},
	"PUT /nodes/{id}/access":         {req: []any{typ[updateNodeAccessRequest]()}, resp: []any{typ[nodeAccessJSON](), typ[ownAccessJSON]()}},
	"GET /nodes/{id}/access/explain": {resp: []any{typ[effectiveAccessJSON]()}},
	"GET /nodes/{id}/archive":        {resp: []any{typ[archive.Listing]()}},
	"GET /nodes/{id}/children":       {resp: []any{typ[childrenResponse]()}},
	"GET /nodes/{id}/content":        {},
	"GET /nodes/{id}/download":       {},
	"GET /nodes/{id}/entries":        {resp: []any{typ[entriesResponse]()}},
	"GET /nodes/{id}/links":          {resp: []any{typ[nodeLinksResponse]()}},
	"GET /nodes/{id}/related":        {},
	"POST /nodes/{id}/restore":       {resp: []any{typ[nodeBody]()}},
	"GET /nodes/{id}/thumbnail":      {},
	"GET /principals":                {resp: []any{typ[principalsResponse]()}},

	"GET /public/{token}/": {resp: []any{obj{"passwordRequired": typ[bool](), "kind": typ[string](),
		"folderName": typ[string](), "maxFileBytes": typ[*int64](), "filesLeft": typ[*int64](),
		"expiresAt": typ[*string](), "item": typ[publicItemJSON](), "downloadsLimited": typ[bool]()}}},
	"GET /public/{token}/children": {resp: []any{obj{"folder": typ[publicItemJSON](),
		"path": typ[[]map[string]string](), "items": typ[[]publicItemJSON](), "truncated": typ[bool]()}}},
	"GET /public/{token}/content":   {},
	"GET /public/{token}/related":   {},
	"GET /public/{token}/download":  {},
	"POST /public/{token}/password": {req: []any{obj{"password": typ[string]()}}},
	"GET /public/{token}/thumbnail": {},
	"* /public/{token}/upload":      {}, // tus
	"* /public/{token}/upload/*":    {}, // tus
	"GET /public/{token}/zip":       {},

	"GET /recent":              {resp: []any{typ[recentResponse]()}},
	"GET /search":              {resp: []any{typ[searchResponse]()}},
	"POST /setup":              {req: []any{typ[setupRequest]()}, resp: []any{obj{"user": typ[userJSON]()}}},
	"POST /setup/checkup":      {req: []any{typ[setupCheckupRequest]()}, resp: []any{typ[checkup.Report]()}},
	"GET /setup/mounts":        {resp: []any{obj{"mounts": typ[[]setup.Mount]()}}},
	"GET /setup/status":        {resp: []any{obj{"done": typ[bool]()}}},
	"POST /setup/test-storage": {req: []any{typ[testStorageRequest]()}, resp: []any{typ[testStorageResponse]()}},
	"POST /setup/verify-code":  {},
	// The restore of a server backup at setup (setup_restore.go, #23).
	"GET /setup/restore": {resp: []any{obj{"folder": obj{"path": typ[string](), "archives": typ[[]restoreArchive]()},
		"upload": typ[*restoreUpload](), "download": typ[*restoreDownloadView](), "job": typ[*restoreJobView](),
		"base_url_from_env": typ[bool]()}}},
	// The restore from a bucket (setup_restore_s3.go, #54).
	"POST /setup/restore/s3/list": {req: []any{typ[restoreS3ListRequest]()}, resp: []any{obj{
		"archives": typ[[]restoreArchive](), "truncated": typ[bool]()}}},
	"POST /setup/restore/s3/download": {req: []any{typ[restoreS3DownloadRequest]()}, resp: []any{obj{"upload": typ[*restoreUpload]()}}},
	"POST /setup/restore/manifest": {req: []any{typ[restoreRequest]()}, resp: []any{obj{
		"manifest": typ[serverbackup.Manifest](), "protection": typ[string](), "mounts": typ[[]restoreMount](),
		"will_migrate": typ[bool](), "base_url_from_env": typ[bool]()}}},
	"POST /setup/restore":             {req: []any{typ[restoreRequest]()}},
	"POST /setup/restore/upload":      {}, // tus
	"HEAD /setup/restore/upload":      {}, // tus
	"PATCH /setup/restore/upload":     {}, // tus
	"POST /setup/restore/upload/*":    {}, // tus
	"HEAD /setup/restore/upload/*":    {}, // tus
	"PATCH /setup/restore/upload/*":   {}, // tus
	"DELETE /setup/restore/upload":    {}, // tus termination
	"DELETE /setup/restore/upload/*":  {}, // tus termination
	"OPTIONS /setup/restore/upload":   {}, // tus
	"OPTIONS /setup/restore/upload/*": {}, // tus
	"GET /spaces":                     {resp: []any{obj{"spaces": typ[[]spaceJSON]()}}},
	"GET /spaces/{id}/children":       {resp: []any{typ[childrenResponse]()}},
	"GET /spaces/{id}/entries":        {resp: []any{typ[entriesResponse]()}},
	"GET /storage/duplicates":         {resp: []any{typ[duplicatesJSON]()}},
	"GET /storage/folders/{id}":       {resp: []any{typ[storageFolderJSON]()}},
	"GET /storage/report":             {resp: []any{typ[storageReportJSON]()}},
	"GET /tasks":                      {resp: []any{obj{"tasks": typ[[]taskJSON](), "cursor": typ[int64]()}}},
	"POST /tasks/{id}/cancel":         {},
	"POST /tasks/{id}/retry":          {resp: []any{typ[taskJSON]()}},
	"GET /trash":                      {resp: []any{obj{"items": typ[[]trashItemJSON]()}}},
	"DELETE /trash":                   {},
	"DELETE /trash/{id}":              {},
	"* /upload":                       {}, // tus
	"* /upload/*":                     {}, // tus
	"POST /zip":                       {req: []any{typ[zipRequest]()}, resp: []any{typ[zipPlanJSON]()}},
	"GET /zip/{token}":                {},
}

// The error body every route uses (errors.go).
var apiV1ErrorBody = typ[errorBody]()

// apiV1RouteKeys walks the real router: "METHOD /pattern", with "*" for a
// route that takes every method (chi's Handle).
func apiV1RouteKeys(t *testing.T) []string {
	t.Helper()
	e := newEnv(t)
	r := chi.NewRouter()
	e.srv.routes(r)
	methods := map[string][]string{}
	err := chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		methods[route] = append(methods[route], method)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for route, ms := range methods {
		if slices.Contains(ms, http.MethodTrace) && slices.Contains(ms, http.MethodConnect) {
			keys = append(keys, "* "+route)
			continue
		}
		for _, m := range ms {
			keys = append(keys, m+" "+route)
		}
	}
	sort.Strings(keys)
	return keys
}

func TestAPIV1RoutesAreListed(t *testing.T) {
	keys := apiV1RouteKeys(t)
	for _, k := range keys {
		if _, ok := apiV1Routes[k]; !ok {
			t.Errorf("route %s is not in apiV1Routes (compat_v1_test.go): add it with the Go types of its request and response bodies", k)
		}
	}
	for k := range apiV1Routes {
		if !slices.Contains(keys, k) {
			t.Errorf("apiV1Routes lists %s, which the router no longer serves: a route of /api/v1 is never removed (docs/compatibility.md)", k)
		}
	}
}

func TestAPIV1Compat(t *testing.T) {
	got := apiV1Facts(t)
	if *updateAPIV1 {
		body := "# The shapes of /api/v1 that clients may rely on (docs/compatibility.md).\n" +
			"# Written by: go test ./internal/api -run TestAPIV1Compat -update\n" +
			strings.Join(got, "\n") + "\n"
		if err := os.WriteFile(apiV1Snapshot, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(apiV1Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for line := range strings.SplitSeq(string(raw), "\n") {
		if line != "" && !strings.HasPrefix(line, "#") {
			want = append(want, line)
		}
	}
	gone, added := lineDiff(want, got)
	if len(gone) > 0 {
		t.Errorf("/api/v1 lost %d line(s) of %s: a field removed, renamed or of another type, a route removed, "+
			"or an error code no longer written. From 1.0 the API only adds (docs/compatibility.md): keep the old "+
			"field or route and add the new one. Renaming a Go type or function changes no JSON but moves its map "+
			"lines: then, and only on purpose, run go test ./internal/api -run TestAPIV1Compat -update "+
			"and say why in the pull request.\n  %s", len(gone), apiV1Snapshot, strings.Join(gone, "\n  "))
	}
	if len(added) > 0 {
		t.Logf("%d new line(s), not yet in %s: record them with go test ./internal/api -run TestAPIV1Compat -update\n  %s",
			len(added), apiV1Snapshot, strings.Join(added, "\n  "))
	}
}

// lineDiff returns the lines of want missing from got, and the lines of got
// missing from want.
func lineDiff(want, got []string) (gone, added []string) {
	in := func(lines []string) map[string]bool {
		m := make(map[string]bool, len(lines))
		for _, l := range lines {
			m[l] = true
		}
		return m
	}
	w, g := in(want), in(got)
	for _, l := range want {
		if !g[l] {
			gone = append(gone, l)
		}
	}
	for _, l := range got {
		if !w[l] {
			added = append(added, l)
		}
	}
	return gone, added
}

// apiV1Facts builds the lines of the snapshot from the code, sorted.
func apiV1Facts(t *testing.T) []string {
	t.Helper()
	var lines []string
	for _, k := range apiV1RouteKeys(t) {
		method, route, _ := strings.Cut(k, " ")
		lines = append(lines, "route "+method+" /api/v1"+route)
		spec := apiV1Routes[k]
		for _, v := range spec.req {
			lines = shapeLines(lines, method+" /api/v1"+route+" request", "", v, nil)
		}
		for _, v := range spec.resp {
			lines = shapeLines(lines, method+" /api/v1"+route+" response", "", v, nil)
		}
	}
	lines = shapeLines(lines, "error body", "", apiV1ErrorBody, nil)
	keys, codes, err := apiV1SourceFacts(".")
	if err != nil {
		t.Fatal(err)
	}
	lines = append(lines, keys...)
	lines = append(lines, codes...)
	sort.Strings(lines)
	return slices.Compact(lines)
}

var (
	jsonMarshaler = typ[json.Marshaler]()
	textMarshaler = typ[encoding.TextMarshaler]()
)

// shapeLines appends a line per JSON value of v (a reflect.Type or an obj)
// at path: its JSON kind, and "nullable" or "optional" when it may be null
// or missing. inProgress stops at a type that contains itself.
func shapeLines(lines []string, prefix, path string, v any, inProgress []reflect.Type) []string {
	line := func(kind string) []string {
		p := path
		if p == "" {
			p = "."
		}
		return append(lines, prefix+" "+p+" "+kind)
	}
	if o, ok := v.(obj); ok {
		lines = line("object")
		for _, k := range slices.Sorted(func(yield func(string) bool) {
			for k := range o {
				if !yield(k) {
					return
				}
			}
		}) {
			lines = shapeLines(lines, prefix, path+"."+k, o[k], inProgress)
		}
		return lines
	}
	t := v.(reflect.Type)
	kind, flags := "", ""
	for t.Kind() == reflect.Pointer {
		flags = " nullable"
		t = t.Elem()
	}
	switch {
	case t == typ[json.RawMessage]():
		return line("any" + flags)
	case t == typ[time.Time]():
		return line("string(time)" + flags)
	case t.Implements(jsonMarshaler) || reflect.PointerTo(t).Implements(jsonMarshaler):
		return line("custom(" + t.String() + ")" + flags)
	case t.Implements(textMarshaler) || reflect.PointerTo(t).Implements(textMarshaler):
		return line("string(" + t.String() + ")" + flags)
	}
	switch t.Kind() {
	case reflect.Bool:
		kind = "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		kind = "number"
	case reflect.String:
		kind = "string"
	case reflect.Interface:
		kind = "any"
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return line("string(base64)" + flags)
		}
		lines = line("array" + flags)
		return shapeLines(lines, prefix, path+"[]", t.Elem(), inProgress)
	case reflect.Map:
		lines = line("object" + flags)
		return shapeLines(lines, prefix, path+".*", t.Elem(), inProgress)
	case reflect.Struct:
		if slices.Contains(inProgress, t) {
			return line("object(recursive " + t.String() + ")" + flags)
		}
		lines = line("object" + flags)
		inProgress = append(inProgress, t)
		for _, f := range jsonFields(t) {
			fp := path + "." + f.name
			ft := f.typ
			if f.asString {
				lines = append(lines, prefix+" "+fp+" string"+f.flags)
				continue
			}
			sub := shapeLines(nil, prefix, fp, ft, inProgress)
			if len(sub) > 0 {
				sub[0] += f.flags
			}
			lines = append(lines, sub...)
		}
		return lines
	default:
		kind = "unsupported(" + t.Kind().String() + ")"
	}
	return line(kind + flags)
}

type jsonField struct {
	name     string
	typ      reflect.Type
	flags    string
	asString bool
}

// jsonFields lists the fields encoding/json writes for struct type t: the
// json tag's name, the fields of embedded structs without a tag name in
// place, and "optional" for omitempty and omitzero.
func jsonFields(t reflect.Type) []jsonField {
	var out []jsonField
	for f := range t.Fields() {
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" {
			et := f.Type
			if et.Kind() == reflect.Pointer {
				et = et.Elem()
			}
			if et.Kind() == reflect.Struct {
				out = append(out, jsonFields(et)...)
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		jf := jsonField{name: name, typ: f.Type}
		for o := range strings.SplitSeq(opts, ",") {
			switch o {
			case "omitempty", "omitzero":
				jf.flags = " optional"
			case "string":
				jf.asString = true
			}
		}
		out = append(out, jf)
	}
	return out
}

// apiV1SourceFacts reads the Go files of dir (not the tests): the keys of
// the map literals each function hands to writeJSON ("map <func> <key>",
// nested keys dotted), and the error codes written as string literals
// ("error <code>": the third argument of writeError, and the code: or
// Code: of a composite literal, as in the apiError variables).
func apiV1SourceFacts(dir string) (keys, codes []string, err error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, nil, err
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, nil, err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if callName(x) == "writeError" && len(x.Args) == 4 {
					if s, ok := stringLit(x.Args[2]); ok {
						codes = append(codes, "error "+s)
					}
				}
			case *ast.KeyValueExpr:
				if id, ok := x.Key.(*ast.Ident); ok && (id.Name == "code" || id.Name == "Code") {
					if s, ok := stringLit(x.Value); ok && errorCodePattern(s) {
						codes = append(codes, "error "+s)
					}
				}
			}
			return true
		})
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			fn := fd.Name.Name
			if fd.Recv != nil && len(fd.Recv.List) == 1 {
				fn = recvName(fd.Recv.List[0].Type) + "." + fn
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if x, ok := n.(*ast.CallExpr); ok && callName(x) == "writeJSON" && len(x.Args) == 3 {
					keys = mapKeys(keys, "map "+fn+" ", "", x.Args[2])
				}
				return true
			})
		}
	}
	return keys, codes, nil
}

// errorCodePattern is the form of an API error code: snake case.
func errorCodePattern(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

func recvName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.StarExpr:
		return "(*" + recvName(x.X) + ")"
	case *ast.Ident:
		return x.Name
	case *ast.IndexExpr:
		return recvName(x.X)
	}
	return fmt.Sprintf("%T", e)
}

func callName(c *ast.CallExpr) string {
	switch f := c.Fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	}
	return ""
}

func stringLit(e ast.Expr) (string, bool) {
	b, ok := e.(*ast.BasicLit)
	if !ok || b.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(b.Value)
	return s, err == nil
}

// mapKeys appends the keys of e when it is a map literal (or &literal),
// and those of the map literals it holds as values.
func mapKeys(keys []string, prefix, path string, e ast.Expr) []string {
	if u, ok := e.(*ast.UnaryExpr); ok {
		e = u.X
	}
	cl, ok := e.(*ast.CompositeLit)
	if !ok {
		return keys
	}
	if _, ok := cl.Type.(*ast.MapType); !ok {
		return keys
	}
	for _, el := range cl.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		k, ok := stringLit(kv.Key)
		if !ok {
			continue
		}
		keys = append(keys, prefix+path+k)
		keys = mapKeys(keys, prefix, path+k+".", kv.Value)
	}
	return keys
}

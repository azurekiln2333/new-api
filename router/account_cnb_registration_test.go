package router

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	cnbRegisterPath = "/api/account/cnb/register"
	cnbOrigin       = "https://synthetic-workspace-9001.cnb.run"
	cnbMoved        = "https://synthetic-restarted-9001.cnb.run"
	cnbImported     = "synthetic-imported-registration-token-not-provisioned"
	cnbAPIKey       = "synthetic-cnb-proxy-key"
	cnbPersonal     = "synthetic-cnb-personal-token"
)

type cnbFixture struct {
	*cpaFixture
	server    *miniredis.Miniredis
	changes   chan model.CNBRegistrationNotice
	registrar *service.CNBRegistrar
	router    *gin.Engine
	secrets   []string
}

func newCNBFixture(t *testing.T) *cnbFixture {
	t.Helper()
	f := &cnbFixture{
		cpaFixture: newCPAFixture(t), server: miniredis.RunT(t),
		changes: make(chan model.CNBRegistrationNotice, 16),
		secrets: []string{cnbAPIKey, cnbPersonal, cnbImported},
	}
	require.NoError(t, f.database.AutoMigrate(&model.CNBRegistration{}))
	f.router, f.registrar = f.node(t)
	t.Cleanup(func() {
		var events []model.AuditEventOutbox
		require.NoError(t, f.peer.Find(&events).Error)
		data, err := common.Marshal(events)
		require.NoError(t, err)
		f.checkRedaction(t, string(data)+f.logs.String()+f.appLogs.String()+strings.Join(f.server.Keys(), "\n"))
	})
	return f
}

func (f *cnbFixture) node(t *testing.T) (*gin.Engine, *service.CNBRegistrar) {
	t.Helper()
	client := redis.NewClient(&redis.Options{Addr: f.server.Addr(), MaxRetries: -1})
	t.Cleanup(func() { assert.NoError(t, client.Close()) })
	registrar := &service.CNBRegistrar{Redis: client, Notifications: f.changes}
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	registerCNBRegistration(engine.Group("/api"), registrar)
	return engine, registrar
}

func (f *cnbFixture) checkRedaction(t *testing.T, text string) {
	t.Helper()
	for i, secret := range f.secrets {
		assert.False(t, strings.Contains(text, secret), "exposed fixture credential %d", i)
	}
}

func createCNBAccount(t *testing.T, org, repo, imported string) *model.Account {
	t.Helper()
	credentials := map[string]common.RawMessage{
		"org":      common.RawMessage(strconv.Quote(org)),
		"repo":     common.RawMessage(strconv.Quote(org + "/" + repo)),
		"apiKey":   common.RawMessage(strconv.Quote(cnbAPIKey)),
		"cnbToken": common.RawMessage(strconv.Quote(cnbPersonal)),
	}
	if imported != "" {
		credentials["registrationToken"] = common.RawMessage(strconv.Quote(imported))
	}
	account, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer(org + "-" + repo), Platform: common.GetPointer("cnb"), Type: common.GetPointer("apikey"),
		Credentials: credentials,
	})
	require.NoError(t, err)
	return account
}

func (f *cnbFixture) rotationProof(t *testing.T, id int) string {
	t.Helper()
	binding, err := common.Marshal(service.AccountManageContext{Action: "update-credentials", IDs: []int{id}})
	require.NoError(t, err)
	proof := f.proof(t, service.VerificationOperation{Scope: service.VerificationScopeAccountManage, Context: binding})
	f.secrets = append(f.secrets, proof)
	return proof
}

func (f *cnbFixture) provision(t *testing.T, org string) (int, string) {
	t.Helper()
	id := createCNBAccount(t, org, "repo", "").Id
	token, err := f.registrar.RotateToken(t.Context(), f.identity, f.rotationProof(t, id), id, 0)
	require.NoError(t, err)
	require.NotEmpty(t, token)
	require.False(t, token == cnbImported)
	f.secrets = append(f.secrets, token)
	return id, token
}

func (f *cnbFixture) state(t *testing.T, id int) model.CNBRegistration {
	t.Helper()
	var row model.CNBRegistration
	require.NoError(t, f.peer.Where("account_id = ?", id).Take(&row).Error)
	return row
}

func (f *cnbFixture) notice(t *testing.T, row model.CNBRegistration) model.CNBRegistrationNotice {
	t.Helper()
	require.True(t, row.PublishPending && row.ProbePending)
	require.Len(t, f.changes, 1)
	got := <-f.changes
	require.Equal(t, model.CNBRegistrationNotice{
		AccountID: row.AccountID, Org: row.Org, Endpoint: row.Endpoint, Revision: row.Revision, Generation: row.Generation,
	}, got)
	return got
}

func cnbRequest(t *testing.T, token, uri string) *http.Request {
	t.Helper()
	body, err := common.Marshal(map[string]string{"uri": uri})
	require.NoError(t, err)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, cnbRegisterPath, strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("X-Reg-Token", token)
	}
	return req
}

func (f *cnbFixture) send(t *testing.T, req *http.Request, status int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	f.checkRedaction(t, w.Body.String()+w.Header().Get("Location"))
	require.Equal(t, status, w.Code)
	if status != http.StatusOK {
		assert.NotContains(t, w.Body.String(), `"ok":true`)
	}
	return w
}

func (f *cnbFixture) register(t *testing.T, req *http.Request, id int, org, endpoint string) model.CNBRegistration {
	t.Helper()
	w := f.send(t, req, http.StatusOK)
	var ack struct {
		OK           bool   `json:"ok"`
		AccountID    int    `json:"account_id"`
		Org          string `json:"org"`
		Endpoint     string `json:"endpoint"`
		RegisteredAt int64  `json:"registered_at"`
		Revision     string `json:"revision"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &ack))
	row := f.state(t, id)
	assert.True(t, ack.OK, "workspace sender reads top-level ok")
	assert.Equal(t, id, ack.AccountID)
	assert.Equal(t, org, ack.Org)
	assert.Equal(t, org, row.Org)
	assert.Equal(t, endpoint, ack.Endpoint)
	assert.Equal(t, endpoint, row.Endpoint)
	assert.Positive(t, row.RegisteredAt)
	assert.Equal(t, row.RegisteredAt, ack.RegisteredAt)
	assert.Positive(t, row.Revision)
	assert.Equal(t, strconv.FormatInt(row.Revision, 10), ack.Revision)
	return row
}

func TestCNBRegistrationCanonicalRoute(t *testing.T) {
	f := newCNBFixture(t)
	routes := f.router.Routes()
	require.Len(t, routes, 1)
	assert.Equal(t, http.MethodPost, routes[0].Method)
	assert.Equal(t, cnbRegisterPath, routes[0].Path)
	account := createCNBAccount(t, "north", "repo", cnbImported)
	f.send(t, cnbRequest(t, cnbImported, cnbOrigin), http.StatusForbidden)
	var count int64
	require.NoError(t, f.peer.Model(&model.CNBRegistration{}).Count(&count).Error)
	assert.Zero(t, count, "importing a token does not provision a callback")
	for _, proof := range []string{"", f.rotationProof(t, account.Id+1)} {
		issued, err := f.registrar.RotateToken(t.Context(), f.identity, proof, account.Id, 0)
		require.Error(t, err)
		assert.Empty(t, issued)
	}
	token, err := f.registrar.RotateToken(t.Context(), f.identity, f.rotationProof(t, account.Id), account.Id, 0)
	require.NoError(t, err)
	require.NotEmpty(t, token)
	require.False(t, token == cnbImported)
	f.secrets = append(f.secrets, token)
	f.send(t, cnbRequest(t, cnbImported, cnbOrigin), http.StatusForbidden)
	for _, path := range []string{"/register", "/ops/register", "/ops/register/1", "/api/account/cnb/register/1"} {
		req := cnbRequest(t, token, cnbOrigin)
		req.URL.Path = path
		f.send(t, req, http.StatusNotFound)
	}
	pat := createAdminSurfacePAT(t, f.root.Id, authz.Permission{Resource: "option", Action: authz.ActionWrite})
	bundle, err := service.CreateLoginSession(f.root.Id, "password", "127.0.0.1", "cnb-fixture")
	require.NoError(t, err)
	f.secrets = append(f.secrets, pat, bundle.RefreshToken, f.browser)
	for _, bearer := range []string{"", f.browser, pat, token} {
		req := cnbRequest(t, "", cnbOrigin)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		req.AddCookie(&http.Cookie{Name: service.RefreshCookieName, Value: bundle.RefreshToken})
		req.AddCookie(&http.Cookie{Name: "X-Reg-Token", Value: token})
		req.URL.RawQuery = "token=" + token
		f.send(t, req, http.StatusForbidden)
	}
	for _, values := range [][]string{{token, token}, {" " + token}, {token + "\t"}, {token + "," + token}} {
		req := cnbRequest(t, "", cnbOrigin)
		for _, value := range values {
			req.Header.Add("X-Reg-Token", value)
		}
		f.send(t, req, http.StatusForbidden)
	}
	assert.Empty(t, f.state(t, account.Id).Endpoint)
	assert.Empty(t, f.changes)
	f.register(t, cnbRequest(t, token, cnbOrigin), account.Id, "north", cnbOrigin)
}

func TestCNBRegistrationKeepaliveAndChange(t *testing.T) {
	f := newCNBFixture(t)
	id, token := f.provision(t, "north")
	otherID, otherToken := f.provision(t, "south")
	require.False(t, token == otherToken)
	require.Empty(t, f.changes, "initial token provisioning has no endpoint to publish")
	other := f.state(t, otherID)
	first := f.register(t, cnbRequest(t, token, "https://synthetic-workspace-{{port}}.cnb.run/"), id, "north", cnbOrigin)
	assert.EqualValues(t, 1, first.Generation)
	initial := f.notice(t, first)
	require.NoError(t, model.AcknowledgeCNBRegistration(t.Context(), initial))
	// Age the row instead of waiting for the next wall-clock second.
	require.NoError(t, f.peer.Model(&model.CNBRegistration{}).Where("account_id = ?", id).UpdateColumn("registered_at", 1).Error)
	keep := f.register(t, cnbRequest(t, token, cnbOrigin), id, "north", cnbOrigin)
	assert.GreaterOrEqual(t, keep.RegisteredAt, first.RegisteredAt)
	assert.LessOrEqual(t, keep.RegisteredAt, time.Now().Unix())
	assert.Equal(t, first.Revision, keep.Revision)
	assert.Equal(t, first.Generation, keep.Generation)
	assert.False(t, keep.PublishPending)
	assert.False(t, keep.ProbePending)
	assert.Empty(t, f.changes)
	moved := f.register(t, cnbRequest(t, token, cnbMoved), id, "north", cnbMoved)
	assert.Greater(t, moved.Revision, first.Revision)
	assert.Equal(t, first.Generation, moved.Generation)
	current := f.notice(t, moved)
	require.ErrorIs(t, model.AcknowledgeCNBRegistration(t.Context(), initial), model.ErrAccountConflict)
	assert.Equal(t, moved, f.state(t, id))
	require.NoError(t, model.AcknowledgeCNBRegistration(t.Context(), current))
	cleared := f.state(t, id)
	assert.False(t, cleared.PublishPending)
	assert.False(t, cleared.ProbePending)
	assert.Equal(t, other, f.state(t, otherID))

	var events []model.AuditEventOutbox
	require.NoError(t, f.peer.Where("action = ? AND success = ?", "account.cnb.register", true).Order("id").Find(&events).Error)
	require.Len(t, events, 3, "including the reusable keepalive")
	for i, host := range []string{"synthetic-workspace-9001.cnb.run", "synthetic-workspace-9001.cnb.run", "synthetic-restarted-9001.cnb.run"} {
		var target struct {
			AccountID int    `json:"account_id"`
			Org       string `json:"org"`
		}
		require.NoError(t, common.UnmarshalJsonStr(events[i].ParamsJson, &target))
		assert.Equal(t, id, target.AccountID)
		assert.Equal(t, "north", target.Org)
		assert.Contains(t, events[i].ParamsJson, host)
		assert.NotEqual(t, f.root.Id, events[i].ActorUserId)
	}
}

func TestCNBRegistrationRotationDuringBodyRead(t *testing.T) {
	f := newCNBFixture(t)
	id, old := f.provision(t, "north")
	first := f.register(t, cnbRequest(t, old, cnbOrigin), id, "north", cnbOrigin)
	previous := f.notice(t, first)
	require.NoError(t, model.AcknowledgeCNBRegistration(t.Context(), previous))
	proof := f.rotationProof(t, id)
	_, peer := f.node(t)

	// Pipe.Write completes only after the handler reads this incomplete object.
	// No EOF or remaining bytes are available until the peer commits rotation.
	reader, writer := io.Pipe()
	req := cnbRequest(t, old, cnbMoved)
	req.Body, req.ContentLength = reader, -1
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer reader.Close()
		f.router.ServeHTTP(w, req)
	}()
	defer func() {
		_ = writer.Close()
		<-done
	}()
	_, err := io.WriteString(writer, `{"uri":"`)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	next, err := peer.RotateToken(ctx, f.identity, proof, id, 1)
	require.NoError(t, err)
	require.NotEmpty(t, next)
	require.False(t, old == next)
	f.secrets = append(f.secrets, next)
	rotated := f.state(t, id)
	assert.EqualValues(t, 2, rotated.Generation)
	assert.Equal(t, cnbOrigin, rotated.Endpoint)
	current := f.notice(t, rotated)
	_, err = io.WriteString(writer, cnbMoved+`"}`)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	<-done
	assert.Equal(t, http.StatusForbidden, w.Code)
	f.checkRedaction(t, w.Body.String())
	f.send(t, cnbRequest(t, old, cnbMoved), http.StatusForbidden)
	require.ErrorIs(t, model.AcknowledgeCNBRegistration(t.Context(), previous), model.ErrAccountConflict)
	assert.Equal(t, rotated, f.state(t, id))
	assert.Empty(t, f.changes)
	require.NoError(t, model.AcknowledgeCNBRegistration(t.Context(), current))
	for _, attempt := range []struct {
		proof string
		gen   int64
	}{{proof, 2}, {f.rotationProof(t, id), 1}} {
		issued, err := f.registrar.RotateToken(t.Context(), f.identity, attempt.proof, id, attempt.gen)
		require.Error(t, err)
		assert.Empty(t, issued)
	}
	f.register(t, cnbRequest(t, next, cnbMoved), id, "north", cnbMoved)
	var rotations []model.AuditEventOutbox
	require.NoError(t, f.peer.Where("action = ? AND success = ?", "account.cnb.rotate", true).Find(&rotations).Error)
	require.Len(t, rotations, 2)
	for _, event := range rotations {
		assert.Equal(t, f.root.Id, event.ActorUserId)
		assert.Contains(t, event.ParamsJson, "north")
	}
}

func TestCNBRegistrationAmbiguousOrganization(t *testing.T) {
	f := newCNBFixture(t)
	first := createCNBAccount(t, "shared", "one", "")
	second := createCNBAccount(t, "shared", "two", "")
	for _, account := range []*model.Account{first, second} {
		issued, err := f.registrar.RotateToken(t.Context(), f.identity, f.rotationProof(t, account.Id), account.Id, 0)
		require.Error(t, err)
		assert.Empty(t, issued)
		stored, err := model.GetAccount(t.Context(), account.Id)
		require.NoError(t, err)
		assert.Equal(t, account.Credentials, stored.Credentials)
	}
	var count int64
	require.NoError(t, f.peer.Model(&model.CNBRegistration{}).Count(&count).Error)
	assert.Zero(t, count)
	assert.Empty(t, f.changes)
}

func TestCNBRegistrationStrictInput(t *testing.T) {
	f := newCNBFixture(t)
	id, token := f.provision(t, "north")
	before := f.state(t, id)
	const valid = `{"uri":"` + cnbOrigin + `"}`
	boundary := valid + strings.Repeat(" ", 4096-len(valid))
	for _, body := range []string{
		"", "null", "[]", "{}", `{"uri":`, `{"uri":null}`, `{"uri":42}`, `{"uri":""}`,
		valid + `{}`, valid + `!`, `{"URI":"` + cnbOrigin + `"}`,
		`{"uri":"` + cnbOrigin + `","org":"north"}`, `{"uri":"` + cnbOrigin + `","port":9001}`,
		`{"uri":"` + cnbOrigin + `","uri":"` + cnbMoved + `"}`,
		`{"uri":"` + cnbOrigin + `","u\u0072i":"` + cnbOrigin + `"}`,
	} {
		req := cnbRequest(t, token, cnbOrigin)
		req.Body, req.ContentLength = io.NopCloser(strings.NewReader(body)), int64(len(body))
		f.send(t, req, http.StatusBadRequest)
	}
	for _, length := range []int64{4097, -1} {
		req := cnbRequest(t, token, cnbOrigin)
		req.Body, req.ContentLength = io.NopCloser(strings.NewReader(boundary+" ")), length
		f.send(t, req, http.StatusRequestEntityTooLarge)
	}
	f.server.FastForward(time.Minute)
	for _, uri := range []string{
		"http://synthetic-9001.cnb.run", "https://127.0.0.1", "https://[::1]", "https://synthetic.cnb.run",
		"https://synthetic-9001.cnb.run.example.test", "https://synthetic-9001.cnb.run.", "https://synthétic-9001.cnb.run",
		"https://" + cnbPersonal + "@synthetic-9001.cnb.run", "https://synthetic-9001%2ecnb.run",
		cnbOrigin + ":443", cnbOrigin + ":8443", cnbOrigin + "/a", cnbOrigin + "/%2e%2e/", cnbOrigin + "/%2f",
		cnbOrigin + "?", cnbOrigin + "?key=" + cnbAPIKey, cnbOrigin + "#", cnbOrigin + "#x", cnbOrigin + "\n",
		"https://{{port}}-9001.cnb.run", "https://synthetic-{{port}}1.cnb.run", "https://synthetic-{{port}}.cnb.run/extra",
	} {
		w := f.send(t, cnbRequest(t, token, uri), http.StatusBadRequest)
		assert.NotContains(t, w.Body.String(), "synthetic-")
	}
	assert.Equal(t, before, f.state(t, id))
	assert.Empty(t, f.changes)
	req := cnbRequest(t, token, cnbOrigin)
	req.Body, req.ContentLength = io.NopCloser(strings.NewReader(boundary)), -1
	f.register(t, req, id, "north", cnbOrigin)
}

func TestCNBRegistrationAuditRollbackAndRelayRestart(t *testing.T) {
	f := newCNBFixture(t)
	id, token := f.provision(t, "north")
	const source = "12345678-1234-4234-9234-123456789abc"
	relay := func(endpoint, revision string) *http.Request {
		req := cnbRequest(t, token, endpoint)
		req.Header.Set("X-Cnb2api-Registration-Relay", "1")
		req.Header.Set("X-Cnb2api-Relay-Source", source)
		req.Header.Set("X-Cnb2api-Relay-Revision", revision)
		return req
	}
	for _, rev := range []string{"0", "01", "9007199254740992"} {
		f.send(t, relay(cnbOrigin, rev), http.StatusBadRequest)
	}
	for _, field := range []string{"X-Cnb2api-Registration-Relay", "X-Cnb2api-Relay-Source", "X-Cnb2api-Relay-Revision"} {
		req := relay(cnbOrigin, "41")
		req.Header.Del(field)
		f.send(t, req, http.StatusBadRequest)
	}
	first := f.register(t, relay(cnbOrigin, "41"), id, "north", cnbOrigin)
	require.NoError(t, model.AcknowledgeCNBRegistration(t.Context(), f.notice(t, first)))
	before := f.state(t, id)
	proof := f.rotationProof(t, id)
	const callback = "cnb:reject-outbox"
	const private = "synthetic-private-driver-detail"
	f.secrets = append(f.secrets, private)
	require.NoError(t, f.database.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if event, ok := tx.Statement.Dest.(*model.AuditEventOutbox); ok && (event.Action == "account.cnb.register" || event.Action == "account.cnb.rotate") {
			_ = tx.AddError(errors.New(private))
		}
	}))
	f.send(t, relay(cnbMoved, "42"), http.StatusServiceUnavailable)
	issued, err := f.registrar.RotateToken(t.Context(), f.identity, proof, id, 1)
	require.Error(t, err)
	assert.Empty(t, issued)
	assert.NotContains(t, err.Error(), private)
	require.NoError(t, f.database.Callback().Create().Remove(callback))
	assert.Equal(t, before, f.state(t, id))
	assert.Empty(t, f.changes)
	// Retry the exact failed receipt. A leaked high-water mark would suppress it.
	moved := f.register(t, relay(cnbMoved, "42"), id, "north", cnbMoved)
	assert.Greater(t, moved.Revision, first.Revision)
	require.NoError(t, model.AcknowledgeCNBRegistration(t.Context(), f.notice(t, moved)))
	require.NoError(t, f.peer.Model(&model.CNBRegistration{}).Where("account_id = ?", id).UpdateColumn("registered_at", 1).Error)
	committed := f.state(t, id)
	f.server.FlushAll()
	f.router, f.registrar = f.node(t)
	require.NoError(t, f.database.AutoMigrate(&model.CNBRegistration{}))
	for _, rev := range []string{"42", "41"} {
		f.register(t, relay(cnbOrigin, rev), id, "north", cnbMoved)
		assert.Equal(t, committed, f.state(t, id))
		assert.Empty(t, f.changes)
	}
	other := relay(cnbOrigin, "1")
	other.Header.Set("X-Cnb2api-Relay-Source", "22345678-1234-4234-9234-123456789abc")
	f.register(t, other, id, "north", cnbOrigin)
}

func TestCNBRegistrationFullNotificationQueue(t *testing.T) {
	f := newCNBFixture(t)
	id, token := f.provision(t, "north")
	for range cap(f.changes) {
		f.changes <- model.CNBRegistrationNotice{}
	}
	req := cnbRequest(t, token, cnbOrigin)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.router.ServeHTTP(w, req)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		<-f.changes
		<-done
		t.Fatal("callback waited for a notification consumer")
	}
	require.Equal(t, http.StatusOK, w.Code)
	row := f.state(t, id)
	assert.Equal(t, cnbOrigin, row.Endpoint)
	assert.True(t, row.PublishPending && row.ProbePending, "durable work survives a full notification queue")
}

func TestCNBRegistrationSharedLimits(t *testing.T) {
	f := newCNBFixture(t)
	id, a := f.provision(t, "north")
	_, b := f.provision(t, "south")
	_, c := f.provision(t, "west")
	peer, _ := f.node(t)
	nodes := []*gin.Engine{f.router, peer}
	request := func(node int, token, ip string, status int) {
		t.Helper()
		req := cnbRequest(t, token, cnbOrigin)
		req.RemoteAddr = ip + ":1234"
		f.router = nodes[node]
		w := f.send(t, req, status)
		if status == http.StatusTooManyRequests {
			seconds, err := strconv.Atoi(w.Header().Get("Retry-After"))
			require.NoError(t, err)
			assert.Positive(t, seconds)
			assert.LessOrEqual(t, seconds, 60)
		}
	}
	const ip = "192.0.2.10"
	for i := range 30 {
		request(i%2, a, []string{ip, "192.0.2.11"}[i%2], http.StatusOK)
	}
	request(1, a, "192.0.2.12", http.StatusTooManyRequests)
	request(0, b, ip, http.StatusOK)
	require.NotEmpty(t, f.server.Keys())
	f.checkRedaction(t, strings.Join(f.server.Keys(), "\n"))
	f.server.FastForward(59 * time.Second)
	request(0, a, ip, http.StatusTooManyRequests)
	f.server.FastForward(time.Second)
	// Two distinct credentials exhaust the IP budget; the third is still fresh.
	for i := range 60 {
		request(i%2, []string{a, b}[i%2], ip, http.StatusOK)
	}
	request(1, c, ip, http.StatusTooManyRequests)
	request(0, c, "192.0.2.13", http.StatusOK)
	f.server.FastForward(59 * time.Second)
	request(0, c, ip, http.StatusTooManyRequests)
	f.server.FastForward(time.Second)
	request(1, c, ip, http.StatusOK)
	before := f.state(t, id)
	f.server.SetError("ERR synthetic-redis-down")
	w := f.send(t, cnbRequest(t, a, cnbMoved), http.StatusServiceUnavailable)
	assert.NotContains(t, w.Body.String(), "synthetic-redis-down")
	assert.Equal(t, before, f.state(t, id))
}

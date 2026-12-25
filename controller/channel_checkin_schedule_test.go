package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelCheckinScheduleAndLoginHandlers(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.ChannelCheckinState{}, &model.AuditLog{}))
	channel := &model.Channel{
		Name: t.Name(), Type: constant.ChannelTypeOpenAI, Models: "checkin-schedule-model", Key: "synthetic-schedule-key",
		Group: "default", Status: common.ChannelStatusEnabled, BaseURL: common.GetPointer("https://site.example.invalid"),
		SiteType: common.GetPointer("newapi"),
	}
	require.NoError(t, channel.Insert())
	path := "/api/channel/" + itoa(channel.Id) + "/checkin/schedule"
	call := func(method, target, body string) (int, map[string]any) {
		c, recorder := channelRequestContext(t, method, target, body, rootID, common.RoleRootUser, nil, false)
		c.Params = gin.Params{{Key: "id", Value: itoa(channel.Id)}}
		if method == http.MethodPut {
			SaveChannelCheckinSchedule(c)
		} else {
			LoginChannelCheckin(c)
		}
		var response struct {
			Success bool           `json:"success"`
			Message any            `json:"message"`
			Data    map[string]any `json:"data"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response), recorder.Body.String())
		return recorder.Code, response.Data
	}

	valid := `{"daily_time":"08:30","time_zone":"UTC","jitter_minutes":15,"paused":false}`
	for _, body := range []string{
		`{}`,
		`{"daily_time":"08:30","time_zone":"UTC","jitter_minutes":15}`,
		`{"daily_time":"25:00","time_zone":"UTC","jitter_minutes":0,"paused":false}`,
		`{"daily_time":"08:30","time_zone":"Local","jitter_minutes":0,"paused":false}`,
		`{"daily_time":"08:30","time_zone":"UTC","jitter_minutes":121,"paused":false}`,
	} {
		status, _ := call(http.MethodPut, path, body)
		assert.Equal(t, http.StatusBadRequest, status, body)
	}
	status, _ := call(http.MethodPut, path, valid)
	assert.Equal(t, http.StatusConflict, status, "a channel without a live binding is a 409")

	require.NoError(t, model.DB.Create(&model.ChannelCheckinState{
		ChannelID: channel.Id, AccountID: 7, BindingID: "binding-schedule", SiteURL: "https://site.example.invalid",
		TimeZone: "UTC", DailyTime: "08:00",
	}).Error)
	status, data := call(http.MethodPut, path, valid)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, "08:30", data["daily_time"])
	assert.Equal(t, "UTC", data["time_zone"])
	assert.Equal(t, float64(15), data["jitter_minutes"])
	assert.Equal(t, false, data["paused"])
	assert.Equal(t, "", data["human_reason"])

	paused := `{"daily_time":"08:30","time_zone":"UTC","jitter_minutes":15,"paused":true}`
	status, data = call(http.MethodPut, path, paused)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, true, data["paused"])
	var stored model.ChannelCheckinState
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Take(&stored).Error)
	assert.True(t, stored.Paused)
	assert.Zero(t, stored.NextRunAt)

	status, _ = call(http.MethodPost, "/api/channel/"+itoa(channel.Id)+"/checkin/login", `{"code":"   "}`)
	assert.Equal(t, http.StatusBadRequest, status, "an empty code is rejected before reaching the site")

	// The summary returns the saved schedule and the current human reason.
	c, recorder := channelRequestContext(t, http.MethodGet, "/api/channel/"+itoa(channel.Id)+"/checkin", "", rootID, common.RoleRootUser, nil, false)
	c.Params = gin.Params{{Key: "id", Value: itoa(channel.Id)}}
	stored.Result, stored.HumanReason = service.ChannelCheckinResultRequiresHuman, service.ChannelCheckinHumanReasonCodeRequired
	require.NoError(t, model.DB.Save(&stored).Error)
	GetChannelCheckin(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	var summary struct {
		Data struct {
			DailyTime   string `json:"daily_time"`
			TimeZone    string `json:"time_zone"`
			Paused      bool   `json:"paused"`
			HumanReason string `json:"human_reason"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &summary))
	assert.Equal(t, "08:30", summary.Data.DailyTime)
	assert.True(t, summary.Data.Paused)
	assert.Equal(t, "code_required", summary.Data.HumanReason)
}

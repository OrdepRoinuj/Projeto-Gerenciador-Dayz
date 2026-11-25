package workshop_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/workshop"
)

func TestDetails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/ISteamRemoteStorage/GetPublishedFileDetails/v1/", r.URL.Path)
		b, _ := io.ReadAll(r.Body)
		v, _ := url.ParseQuery(string(b))
		assert.Equal(t, "3", v.Get("itemcount"))
		assert.Equal(t, "1559212036", v.Get("publishedfileids[0]"))
		_, _ = w.Write([]byte(`{"response":{"result":1,"resultcount":3,"publishedfiledetails":[
			{"publishedfileid":"1559212036","result":1,"title":"Community Framework","time_updated":1731004800,"consumer_app_id":221100,"visibility":0,"banned":0},
			{"publishedfileid":"2","result":9},
			{"publishedfileid":"3","result":1,"title":"Privado","time_updated":"1","visibility":2,"banned":false}
		]}}`))
	}))
	defer srv.Close()

	c := &workshop.Client{HTTP: srv.Client(), BaseURL: srv.URL}
	items, err := c.Details(context.Background(), []string{"1559212036", "2", "3"})
	require.NoError(t, err)
	cf := items["1559212036"]
	assert.Equal(t, "Community Framework", cf.Title)
	assert.EqualValues(t, 1731004800, cf.TimeUpdated)
	assert.Equal(t, "ok", cf.RemoteStatus())
	assert.Equal(t, "removed", items["2"].RemoteStatus())
	assert.Equal(t, "private", items["3"].RemoteStatus())

	_, err = c.Details(context.Background(), []string{"abc"})
	require.Error(t, err)
}

func TestParseID(t *testing.T) {
	for in, want := range map[string]string{
		"1559212036": "1559212036",
		"https://steamcommunity.com/sharedfiles/filedetails/?id=1564026768":             "1564026768",
		"https://steamcommunity.com/sharedfiles/filedetails/?id=1559212036&searchtext=": "1559212036",
	} {
		got, err := workshop.ParseID(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got)
	}
	_, err := workshop.ParseID("https://steamcommunity.com/app/221100")
	require.Error(t, err)
}

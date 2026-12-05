package client

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bndr/gojenkins"
	"github.com/innogames/slack-bot/v2/bot/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetJobRequestPath(t *testing.T) {
	tests := []struct {
		name         string
		jobName      string
		expectedPath string
	}{
		{
			name:         "root job",
			jobName:      "deployer",
			expectedPath: "/job/deployer/api/json",
		},
		{
			name:         "multibranch main child",
			jobName:      "deployer/main",
			expectedPath: "/job/deployer/job/main/api/json",
		},
		{
			name:         "multibranch pull request child",
			jobName:      "deployer/PR-123",
			expectedPath: "/job/deployer/job/PR-123/api/json",
		},
		{
			name:         "branch name with encoded slash",
			jobName:      "deployer/feature%2Ffoo",
			expectedPath: "/job/deployer/job/feature%2Ffoo/api/json",
		},
		{
			name:         "branch name with encoded special characters",
			jobName:      "folder/deployer/bugfix%2FABC-123%2Btest",
			expectedPath: "/job/folder/job/deployer/job/bugfix%2FABC-123%2Btest/api/json",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var actualPath string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				actualPath = r.URL.EscapedPath()
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{}`)
			}))
			defer server.Close()

			client := &jenkinsClientImpl{
				client: gojenkins.CreateJenkins(server.Client(), server.URL),
			}

			_, err := client.GetJob(context.Background(), test.jobName)
			require.NoError(t, err)
			assert.Equal(t, test.expectedPath, actualPath)
		})
	}
}

func TestBuildMultibranchJob(t *testing.T) {
	var requests []string
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, fmt.Sprintf("%s %s", r.Method, r.URL.EscapedPath()))

		if r.URL.Path == "/crumbIssuer/api/json" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"crumbRequestField":"Jenkins-Crumb","crumb":"crumb-value"}`)
			return
		}

		if r.Method == http.MethodPost {
			assert.Equal(t, "crumb-value", r.Header.Get("Jenkins-Crumb"))
			assert.NoError(t, r.ParseForm())
			assert.Equal(t, "bar", r.Form.Get("foo"))
			w.Header().Set("Location", server.URL+"/queue/item/42/")
			w.WriteHeader(http.StatusCreated)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"property":[{"parameterDefinitions":[{"name":"foo"}]}]}`)
	}))
	defer server.Close()

	client := &jenkinsClientImpl{
		client: gojenkins.CreateJenkins(server.Client(), server.URL),
	}

	queueID, err := client.BuildJob(
		context.Background(),
		"deployer/feature%2Ffoo",
		map[string]string{"foo": "bar"},
	)
	require.NoError(t, err)
	assert.Equal(t, int64(42), queueID)
	assert.Equal(t, []string{
		"GET /job/deployer/job/feature%2Ffoo/api/json",
		"GET /job/deployer/job/feature%2Ffoo/api/json",
		"GET /job/deployer/job/feature%2Ffoo/api/json",
		"GET /crumbIssuer/api/json",
		"POST /job/deployer/job/feature%2Ffoo/buildWithParameters",
	}, requests)
}

// Jenkins binds the CSRF crumb to the web session: with password auth the POST needs both, the crumb and the session cookie.
func TestBuildJobSendsCrumbSessionCookie(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/crumbIssuer/api/json":
			http.SetCookie(w, &http.Cookie{Name: "JSESSIONID", Value: "session-1", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"crumbRequestField":"Jenkins-Crumb","crumb":"crumb-value"}`)
		case r.Method == http.MethodPost:
			cookie, err := r.Cookie("JSESSIONID")
			if err != nil || cookie.Value != "session-1" || r.Header.Get("Jenkins-Crumb") != "crumb-value" {
				http.Error(w, "No valid crumb was included in the request", http.StatusForbidden)
				return
			}
			w.Header().Set("Location", server.URL+"/queue/item/42/")
			w.WriteHeader(http.StatusCreated)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{}`)
		}
	}))
	defer server.Close()

	jenkins, err := GetClient(config.Jenkins{Host: server.URL, Username: "user", Password: "password"})
	require.NoError(t, err)

	queueID, err := jenkins.BuildJob(context.Background(), "deployer", nil)
	require.NoError(t, err)
	assert.Equal(t, int64(42), queueID)
}

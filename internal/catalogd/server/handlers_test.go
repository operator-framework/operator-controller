package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/graphql-go/graphql"
	"go.uber.org/mock/gomock"

	"github.com/operator-framework/operator-controller/internal/catalogd/server"
	mockcatalogdserver "github.com/operator-framework/operator-controller/internal/testutil/mock/catalogdserver"
	mockcatalogdservice "github.com/operator-framework/operator-controller/internal/testutil/mock/catalogdservice"
)

func TestHandleV1GraphQL_MethodNotAllowed(t *testing.T) {
	ctrl := gomock.NewController(t)
	rootURL, _ := url.Parse("http://localhost/")
	store := mockcatalogdserver.NewMockCatalogStore(ctrl)
	graphqlSvc := mockcatalogdservice.NewMockGraphQLService(ctrl)

	handlers := server.NewCatalogHandlers(store, graphqlSvc, rootURL, server.MetasHandlerDisabled, server.GraphQLQueriesEnabled)
	handler := handlers.Handler()

	req := httptest.NewRequest(http.MethodGet, "/test-catalog/api/v1/graphql", nil)
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("Expected status %d, got %d", http.StatusMethodNotAllowed, w.Code)
	}
}

func TestHandleV1GraphQL_InvalidCatalogName(t *testing.T) {
	ctrl := gomock.NewController(t)
	rootURL, _ := url.Parse("http://localhost/")
	store := mockcatalogdserver.NewMockCatalogStore(ctrl)
	graphqlSvc := mockcatalogdservice.NewMockGraphQLService(ctrl)

	handlers := server.NewCatalogHandlers(store, graphqlSvc, rootURL, server.MetasHandlerDisabled, server.GraphQLQueriesEnabled)
	handler := handlers.Handler()

	req := httptest.NewRequest(http.MethodPost, "/INVALID-CATALOG-NAME/api/v1/graphql", strings.NewReader(`{"query": "{ summary { totalSchemas } }"}`))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("Expected status %d, got %d", http.StatusBadRequest, w.Code)
	}
}

func TestHandleV1GraphQL_InvalidJSON(t *testing.T) {
	ctrl := gomock.NewController(t)
	rootURL, _ := url.Parse("http://localhost/")
	store := mockcatalogdserver.NewMockCatalogStore(ctrl)
	graphqlSvc := mockcatalogdservice.NewMockGraphQLService(ctrl)

	handlers := server.NewCatalogHandlers(store, graphqlSvc, rootURL, server.MetasHandlerDisabled, server.GraphQLQueriesEnabled)
	handler := handlers.Handler()

	req := httptest.NewRequest(http.MethodPost, "/test-catalog/api/v1/graphql", strings.NewReader(`{invalid json`))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("Expected status %d, got %d", http.StatusBadRequest, w.Code)
	}
}

func TestHandleV1GraphQL_EmptyQuery(t *testing.T) {
	ctrl := gomock.NewController(t)
	rootURL, _ := url.Parse("http://localhost/")
	store := mockcatalogdserver.NewMockCatalogStore(ctrl)
	graphqlSvc := mockcatalogdservice.NewMockGraphQLService(ctrl)

	handlers := server.NewCatalogHandlers(store, graphqlSvc, rootURL, server.MetasHandlerDisabled, server.GraphQLQueriesEnabled)
	handler := handlers.Handler()

	req := httptest.NewRequest(http.MethodPost, "/test-catalog/api/v1/graphql", strings.NewReader(`{"query": ""}`))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("Expected status %d, got %d", http.StatusBadRequest, w.Code)
	}
	if !strings.Contains(w.Body.String(), "Query cannot be empty") {
		t.Errorf("Expected error message about empty query, got: %s", w.Body.String())
	}
}

func TestHandleV1GraphQL_QueryTooLarge(t *testing.T) {
	ctrl := gomock.NewController(t)
	rootURL, _ := url.Parse("http://localhost/")
	store := mockcatalogdserver.NewMockCatalogStore(ctrl)
	graphqlSvc := mockcatalogdservice.NewMockGraphQLService(ctrl)

	handlers := server.NewCatalogHandlers(store, graphqlSvc, rootURL, server.MetasHandlerDisabled, server.GraphQLQueriesEnabled)
	handler := handlers.Handler()

	// Create a query larger than 100KB
	largeQuery := strings.Repeat("a", 100001)
	req := httptest.NewRequest(http.MethodPost, "/test-catalog/api/v1/graphql", strings.NewReader(`{"query": "`+largeQuery+`"}`))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("Expected status %d, got %d", http.StatusBadRequest, w.Code)
	}
}

func TestHandleV1GraphQL_BodyTooLarge(t *testing.T) {
	ctrl := gomock.NewController(t)
	rootURL, _ := url.Parse("http://localhost/")
	store := mockcatalogdserver.NewMockCatalogStore(ctrl)
	graphqlSvc := mockcatalogdservice.NewMockGraphQLService(ctrl)

	handlers := server.NewCatalogHandlers(store, graphqlSvc, rootURL, server.MetasHandlerDisabled, server.GraphQLQueriesEnabled)
	handler := handlers.Handler()

	// Create a body larger than 1MB
	largeBody := strings.Repeat("a", 1<<20+1)
	req := httptest.NewRequest(http.MethodPost, "/test-catalog/api/v1/graphql", strings.NewReader(largeBody))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	// MaxBytesReader should cause this to fail during decode
	if w.Code != http.StatusBadRequest {
		t.Errorf("Expected status %d, got %d", http.StatusBadRequest, w.Code)
	}
}

func TestHandleV1GraphQL_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	rootURL, _ := url.Parse("http://localhost/")

	store := mockcatalogdserver.NewMockCatalogStore(ctrl)

	expectedResult := &graphql.Result{
		Data: map[string]interface{}{
			"summary": map[string]interface{}{
				"totalSchemas": 3,
			},
		},
	}

	graphqlSvc := mockcatalogdservice.NewMockGraphQLService(ctrl)
	graphqlSvc.EXPECT().ExecuteQuery(gomock.Any(), "test-catalog", "{ summary { totalSchemas } }").Return(expectedResult, nil)

	handlers := server.NewCatalogHandlers(store, graphqlSvc, rootURL, server.MetasHandlerDisabled, server.GraphQLQueriesEnabled)
	handler := handlers.Handler()

	query := `{"query": "{ summary { totalSchemas } }"}`
	req := httptest.NewRequest(http.MethodPost, "/test-catalog/api/v1/graphql", strings.NewReader(query))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("Expected status %d, got %d", http.StatusOK, w.Code)
	}

	if w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("Expected Content-Type application/json, got %s", w.Header().Get("Content-Type"))
	}

	var result map[string]interface{}
	if err := json.NewDecoder(w.Body).Decode(&result); err != nil {
		t.Fatalf("Failed to decode response: %v", err)
	}

	// Verify the result structure
	data, ok := result["data"].(map[string]interface{})
	if !ok {
		t.Error("Expected data field in response")
	}
	summary, ok := data["summary"].(map[string]interface{})
	if !ok {
		t.Error("Expected summary field in data")
	}
	totalSchemas, ok := summary["totalSchemas"].(float64) // JSON numbers decode to float64
	if !ok || totalSchemas != 3 {
		t.Errorf("Expected totalSchemas to be 3, got %v", summary["totalSchemas"])
	}
}

func TestHandleV1GraphQL_CatalogNotFoundError(t *testing.T) {
	ctrl := gomock.NewController(t)
	rootURL, _ := url.Parse("http://localhost/")

	store := mockcatalogdserver.NewMockCatalogStore(ctrl)

	graphqlSvc := mockcatalogdservice.NewMockGraphQLService(ctrl)
	graphqlSvc.EXPECT().ExecuteQuery(gomock.Any(), "test-catalog", "{ summary { totalSchemas } }").Return(nil, fs.ErrNotExist)

	handlers := server.NewCatalogHandlers(store, graphqlSvc, rootURL, server.MetasHandlerDisabled, server.GraphQLQueriesEnabled)
	handler := handlers.Handler()

	query := `{"query": "{ summary { totalSchemas } }"}`
	req := httptest.NewRequest(http.MethodPost, "/test-catalog/api/v1/graphql", strings.NewReader(query))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("Expected status %d, got %d", http.StatusNotFound, w.Code)
	}
}

func TestHandleV1GraphQL_ExecuteQueryError(t *testing.T) {
	ctrl := gomock.NewController(t)
	rootURL, _ := url.Parse("http://localhost/")

	store := mockcatalogdserver.NewMockCatalogStore(ctrl)

	graphqlSvc := mockcatalogdservice.NewMockGraphQLService(ctrl)
	graphqlSvc.EXPECT().ExecuteQuery(gomock.Any(), "test-catalog", "{ summary { totalSchemas } }").Return(nil, context.DeadlineExceeded)

	handlers := server.NewCatalogHandlers(store, graphqlSvc, rootURL, server.MetasHandlerDisabled, server.GraphQLQueriesEnabled)
	handler := handlers.Handler()

	query := `{"query": "{ summary { totalSchemas } }"}`
	req := httptest.NewRequest(http.MethodPost, "/test-catalog/api/v1/graphql", strings.NewReader(query))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Errorf("Expected status %d, got %d", http.StatusInternalServerError, w.Code)
	}
}

func TestAllowedMethodsHandler_POSTOnlyForGraphQL(t *testing.T) {
	ctrl := gomock.NewController(t)
	rootURL, _ := url.Parse("http://localhost/")
	store := mockcatalogdserver.NewMockCatalogStore(ctrl)

	graphqlSvc := mockcatalogdservice.NewMockGraphQLService(ctrl)
	graphqlSvc.EXPECT().ExecuteQuery(gomock.Any(), "test-catalog", "{ summary { totalSchemas } }").Return(nil, nil)

	handlers := server.NewCatalogHandlers(store, graphqlSvc, rootURL, server.MetasHandlerDisabled, server.GraphQLQueriesEnabled)
	handler := handlers.Handler()

	// Test POST to GraphQL endpoint - should be allowed
	graphqlReq := httptest.NewRequest(http.MethodPost, "/test-catalog/api/v1/graphql", bytes.NewReader([]byte(`{"query": "{ summary { totalSchemas } }"}`)))
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, graphqlReq)

	// Should not return 405 Method Not Allowed at the router level
	// (handler itself returns 405 for GET, but router allows POST through)
	if w.Code == http.StatusMethodNotAllowed && strings.Contains(w.Body.String(), "Method Not Allowed") {
		t.Error("POST should be allowed for GraphQL endpoint at router level")
	}
}

func TestHandleV1Metas_IfModifiedSince(t *testing.T) {
	const catalogContent = `{"schema":"olm.package","name":"foo"}` + "\n"
	modTime := time.Date(2025, time.January, 2, 3, 4, 5, 0, time.UTC)

	for _, tc := range []struct {
		name            string
		ifModifiedSince string
		expectedCode    int
		expectedBody    string
	}{
		{
			name:            "not modified since the given time",
			ifModifiedSince: modTime.Format(http.TimeFormat),
			expectedCode:    http.StatusNotModified,
			expectedBody:    "",
		},
		{
			name:            "modified since the given time",
			ifModifiedSince: modTime.Add(-time.Hour).Format(http.TimeFormat),
			expectedCode:    http.StatusOK,
			expectedBody:    catalogContent,
		},
		{
			// RFC 9110 section 13.1.3: a recipient MUST ignore the
			// If-Modified-Since header field if the field value is not a
			// valid HTTP-date.
			name:            "invalid date is ignored",
			ifModifiedSince: "not-a-date",
			expectedCode:    http.StatusOK,
			expectedBody:    catalogContent,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalogFile, err := os.Create(filepath.Join(t.TempDir(), "catalog.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := catalogFile.WriteString(catalogContent); err != nil {
				t.Fatal(err)
			}
			if _, err := catalogFile.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(catalogFile.Name(), modTime, modTime); err != nil {
				t.Fatal(err)
			}
			catalogStat, err := os.Stat(catalogFile.Name())
			if err != nil {
				t.Fatal(err)
			}

			ctrl := gomock.NewController(t)
			rootURL, _ := url.Parse("http://localhost/")
			store := mockcatalogdserver.NewMockCatalogStore(ctrl)
			store.EXPECT().GetCatalogData("test-catalog").Return(catalogFile, catalogStat, nil)

			handlers := server.NewCatalogHandlers(store, nil, rootURL, server.MetasHandlerEnabled, server.GraphQLQueriesDisabled)
			handler := handlers.Handler()

			req := httptest.NewRequest(http.MethodGet, "/test-catalog/api/v1/metas", nil)
			req.Header.Set("If-Modified-Since", tc.ifModifiedSince)
			w := httptest.NewRecorder()

			handler.ServeHTTP(w, req)

			if w.Code != tc.expectedCode {
				t.Errorf("Expected status %d, got %d", tc.expectedCode, w.Code)
			}
			if w.Body.String() != tc.expectedBody {
				t.Errorf("Expected body %q, got %q", tc.expectedBody, w.Body.String())
			}
		})
	}
}

// TestHandleV1Metas_Preconditions covers the conditional request headers other
// than If-Modified-Since. The metas handler does not set an ETag, so no entity
// tag ever matches and only the wildcard "*" matches an existing catalog.
func TestHandleV1Metas_Preconditions(t *testing.T) {
	const catalogContent = `{"schema":"olm.package","name":"foo"}` + "\n"
	modTime := time.Date(2025, time.January, 2, 3, 4, 5, 0, time.UTC)

	for _, tc := range []struct {
		name         string
		method       string
		header       string
		value        string
		expectedCode int
		expectedBody string
	}{
		{
			name:         "If-Unmodified-Since after the modification time",
			method:       http.MethodGet,
			header:       "If-Unmodified-Since",
			value:        modTime.Add(time.Hour).Format(http.TimeFormat),
			expectedCode: http.StatusOK,
			expectedBody: catalogContent,
		},
		{
			name:         "If-Unmodified-Since equal to the modification time",
			method:       http.MethodGet,
			header:       "If-Unmodified-Since",
			value:        modTime.Format(http.TimeFormat),
			expectedCode: http.StatusOK,
			expectedBody: catalogContent,
		},
		{
			name:         "If-Unmodified-Since before the modification time",
			method:       http.MethodGet,
			header:       "If-Unmodified-Since",
			value:        modTime.Add(-time.Hour).Format(http.TimeFormat),
			expectedCode: http.StatusPreconditionFailed,
			expectedBody: "",
		},
		{
			name:         "invalid If-Unmodified-Since is ignored",
			method:       http.MethodGet,
			header:       "If-Unmodified-Since",
			value:        "not-a-date",
			expectedCode: http.StatusOK,
			expectedBody: catalogContent,
		},
		{
			name:         "If-Match wildcard",
			method:       http.MethodGet,
			header:       "If-Match",
			value:        "*",
			expectedCode: http.StatusOK,
			expectedBody: catalogContent,
		},
		{
			name:         "If-Match with an entity tag",
			method:       http.MethodGet,
			header:       "If-Match",
			value:        `"abc"`,
			expectedCode: http.StatusPreconditionFailed,
			expectedBody: "",
		},
		{
			name:         "If-Match with a list of weak and strong entity tags",
			method:       http.MethodGet,
			header:       "If-Match",
			value:        `W/"abc", "def"`,
			expectedCode: http.StatusPreconditionFailed,
			expectedBody: "",
		},
		{
			name:         "If-Match with an invalid entity tag",
			method:       http.MethodGet,
			header:       "If-Match",
			value:        `abc`,
			expectedCode: http.StatusPreconditionFailed,
			expectedBody: "",
		},
		{
			name:         "If-None-Match wildcard on GET",
			method:       http.MethodGet,
			header:       "If-None-Match",
			value:        "*",
			expectedCode: http.StatusNotModified,
			expectedBody: "",
		},
		{
			name:         "If-None-Match wildcard on HEAD",
			method:       http.MethodHead,
			header:       "If-None-Match",
			value:        "*",
			expectedCode: http.StatusNotModified,
			expectedBody: "",
		},
		{
			name:         "If-None-Match with an entity tag",
			method:       http.MethodGet,
			header:       "If-None-Match",
			value:        `"abc"`,
			expectedCode: http.StatusOK,
			expectedBody: catalogContent,
		},
		{
			name:         "If-None-Match with a list of entity tags",
			method:       http.MethodGet,
			header:       "If-None-Match",
			value:        `W/"abc" , "def"`,
			expectedCode: http.StatusOK,
			expectedBody: catalogContent,
		},
		{
			name:         "If-None-Match wildcard after an entity tag",
			method:       http.MethodGet,
			header:       "If-None-Match",
			value:        `"abc", *`,
			expectedCode: http.StatusNotModified,
			expectedBody: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalogFile, err := os.Create(filepath.Join(t.TempDir(), "catalog.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := catalogFile.WriteString(catalogContent); err != nil {
				t.Fatal(err)
			}
			if _, err := catalogFile.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(catalogFile.Name(), modTime, modTime); err != nil {
				t.Fatal(err)
			}
			catalogStat, err := os.Stat(catalogFile.Name())
			if err != nil {
				t.Fatal(err)
			}

			ctrl := gomock.NewController(t)
			rootURL, _ := url.Parse("http://localhost/")
			store := mockcatalogdserver.NewMockCatalogStore(ctrl)
			store.EXPECT().GetCatalogData("test-catalog").Return(catalogFile, catalogStat, nil)

			handlers := server.NewCatalogHandlers(store, nil, rootURL, server.MetasHandlerEnabled, server.GraphQLQueriesDisabled)
			handler := handlers.Handler()

			req := httptest.NewRequest(tc.method, "/test-catalog/api/v1/metas", nil)
			req.Header.Set(tc.header, tc.value)
			w := httptest.NewRecorder()

			handler.ServeHTTP(w, req)

			if w.Code != tc.expectedCode {
				t.Errorf("Expected status %d, got %d", tc.expectedCode, w.Code)
			}
			if w.Body.String() != tc.expectedBody {
				t.Errorf("Expected body %q, got %q", tc.expectedBody, w.Body.String())
			}
		})
	}
}

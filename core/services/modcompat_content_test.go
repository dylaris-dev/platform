package services

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestBuildMatrixDoesNotRequireForgeTagForResourcePack(t *testing.T) {
	previous := compatHTTP
	defer func() { compatHTTP = previous }()
	compatHTTP = &http.Client{Transport: publishingContractTransport(func(r *http.Request) (*http.Response, error) {
		facets := r.URL.Query().Get("facets")
		hits := []map[string]string{}
		if !strings.Contains(facets, "versions:") {
			hits = append(hits, map[string]string{"project_id": "mod"}, map[string]string{"project_id": "resource"})
		} else if strings.Contains(facets, "categories:forge") {
			hits = append(hits, map[string]string{"project_id": "mod"})
		} else {
			hits = append(hits, map[string]string{"project_id": "resource"})
		}
		body, _ := json.Marshal(map[string]interface{}{"hits": hits})
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}
	matrix, err := BuildMatrix(context.Background(), CompatRequest{Items: []CompatItem{{Key: "mod", ProjectID: "mod", ContentType: "mod", Side: "both"}, {Key: "resource", ProjectID: "resource", ContentType: "resourcepack", Side: "client"}}, Loader: "forge", Targets: []string{"1.20.1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(matrix.Lines) != 1 || len(matrix.Lines[0].Versions[0].Missing) != 0 {
		t.Fatalf("resource pack was incorrectly filtered by Forge: %+v", matrix)
	}
}

// The matrix has to accept what an install accepts: Quilt loads Fabric mods, a
// Paper server runs Spigot plugins of the same Minecraft line.
func TestBuildMatrixAsksForEveryLoaderTheServerAccepts(t *testing.T) {
	previous := compatHTTP
	defer func() { compatHTTP = previous }()
	releases := []string{"1.21.5", "1.21.4", "1.21.3", "1.21", "1.20.6"}
	for _, tc := range []struct {
		loader               string
		categories, versions []string
	}{
		{"quilt", []string{"categories:quilt", "categories:fabric"}, []string{"versions:1.21.4"}},
		{"fabric", []string{"categories:fabric"}, []string{"versions:1.21.4"}},
		{"paper", []string{"categories:paper", "categories:spigot", "categories:bukkit"},
			[]string{"versions:1.21.4", "versions:1.21.5", "versions:1.21.3", "versions:1.21"}},
		{"waterfall", []string{"categories:waterfall", "categories:bungeecord"}, nil},
		{"vanilla", []string{"categories:vanilla"}, []string{"versions:1.21.4"}},
	} {
		t.Run(tc.loader, func(t *testing.T) {
			var categories, versions []string
			compatHTTP = &http.Client{Transport: publishingContractTransport(func(r *http.Request) (*http.Response, error) {
				var facets [][]string
				if err := json.Unmarshal([]byte(r.URL.Query().Get("facets")), &facets); err != nil {
					t.Error(err)
				}
				for _, group := range facets {
					switch {
					case strings.HasPrefix(group[0], "categories:"):
						categories = group
					case strings.HasPrefix(group[0], "versions:"):
						versions = group
					}
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"hits":[{"project_id":"p"}]}`))}, nil
			})}
			_, err := BuildMatrix(context.Background(), CompatRequest{Items: []CompatItem{{Key: "p", ProjectID: "p"}}, Loader: tc.loader, Targets: []string{"1.21.4"}, Releases: releases})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(categories, tc.categories) || !reflect.DeepEqual(versions, tc.versions) {
				t.Errorf("asked for %v and %v, want %v and %v", categories, versions, tc.categories, tc.versions)
			}
		})
	}
}

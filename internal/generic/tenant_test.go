package generic

import (
	"net/http"
	"testing"
)

// The API server answers the metadata client in protobuf when asked, and
// the tenant filter reads only JSON.
func TestAcceptJSON(t *testing.T) {
	for accept, want := range map[string]string{
		"application/vnd.kubernetes.protobuf;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1,application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1,application/json": "application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1,application/json",
		"application/json;as=Table;v=v1;g=meta.k8s.io,application/json": "application/json;as=Table;v=v1;g=meta.k8s.io,application/json",
		"application/vnd.kubernetes.protobuf":                           "application/vnd.kubernetes.protobuf",
	} {
		req, _ := http.NewRequest(http.MethodGet, "https://api.example/api/v1/namespaces", nil)
		req.Header.Set("Accept", accept)
		if got := acceptJSON(req).Header.Get("Accept"); got != want {
			t.Errorf("acceptJSON(%q) = %q, want %q", accept, got, want)
		}
	}
}

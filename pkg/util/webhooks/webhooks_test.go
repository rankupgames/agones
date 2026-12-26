// Copyright 2018 Google LLC All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package webhooks

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	agonesv1 "agones.dev/agones/pkg/apis/agones/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestWebHookAddHandler(t *testing.T) {
	t.Parallel()

	type testHandler struct {
		gk schema.GroupKind
		op admissionv1.Operation
	}
	type expected struct {
		count int
	}
	fixtures := map[string]struct {
		handlers []testHandler
		expected expected
	}{
		"single, matching": {
			handlers: []testHandler{{gk: schema.GroupKind{Group: "group", Kind: "kind"}, op: admissionv1.Create}},
			expected: expected{count: 1},
		},
		"double, one matching op": {
			expected: expected{count: 1},
			handlers: []testHandler{
				{gk: schema.GroupKind{Group: "group", Kind: "kind"}, op: admissionv1.Create},
				{gk: schema.GroupKind{Group: "group", Kind: "kind"}, op: admissionv1.Update},
			},
		},
		"double, one matching group": {
			expected: expected{count: 1},
			handlers: []testHandler{
				{gk: schema.GroupKind{Group: "group", Kind: "kind"}, op: admissionv1.Create},
				{gk: schema.GroupKind{Group: "nope", Kind: "kind"}, op: admissionv1.Create},
			},
		},
		"double, one matching kind": {
			expected: expected{count: 1},
			handlers: []testHandler{
				{gk: schema.GroupKind{Group: "group", Kind: "kind"}, op: admissionv1.Create},
				{gk: schema.GroupKind{Group: "group", Kind: "nope"}, op: admissionv1.Create},
			},
		},
		"double, both matching": {
			expected: expected{count: 2},
			handlers: []testHandler{
				{gk: schema.GroupKind{Group: "group", Kind: "kind"}, op: admissionv1.Create},
				{gk: schema.GroupKind{Group: "group", Kind: "kind"}, op: admissionv1.Create},
			},
		},
	}

	for k, handles := range fixtures {
		t.Run(k, func(t *testing.T) {
			fixture := admissionv1.AdmissionReview{Request: &admissionv1.AdmissionRequest{
				Kind:      metav1.GroupVersionKind{Kind: "kind", Group: "group", Version: "version"},
				Operation: admissionv1.Create,
				UID:       "1234"}}

			callCount := 0
			mux := http.NewServeMux()
			wh := NewWebHook(mux)

			for _, th := range handles.handlers {
				wh.AddHandler("/test", th.gk, th.op, func(review admissionv1.AdmissionReview) (admissionv1.AdmissionReview, error) {
					assert.Equal(t, fixture.Request, review.Request)
					assert.True(t, review.Response.Allowed)
					callCount++
					return review, nil
				})
			}

			response := serveReview(t, mux, fixture)
			assert.True(t, response.Allowed)
			assert.Equal(t, handles.expected.count, callCount, "[%v] /test should have been called for %#v", k, handles)
		})
	}
}

func TestWebHookFleetValidationHandler(t *testing.T) {
	t.Parallel()

	fixture := admissionv1.AdmissionReview{Request: &admissionv1.AdmissionRequest{
		Kind:      metav1.GroupVersionKind{Kind: "Fleet", Group: "agones.dev", Version: "v1"},
		Operation: admissionv1.Create,
		Object: runtime.RawExtension{Raw: []byte(`{
			"spec": {"template": {"spec": {"template": {"spec": {"containers": [{"name": false}]}}}}}
		}`)},
		UID: "1234",
	}}

	var validationErr error
	mux := http.NewServeMux()
	wh := NewWebHook(mux)
	wh.AddHandler("/test", schema.GroupKind{Group: "agones.dev", Kind: "Fleet"}, admissionv1.Create,
		func(review admissionv1.AdmissionReview) (admissionv1.AdmissionReview, error) {
			validationErr = json.Unmarshal(review.Request.Object.Raw, &agonesv1.Fleet{})
			return review, validationErr
		})

	response := serveReview(t, mux, fixture)
	var typeErr *json.UnmarshalTypeError
	require.ErrorAs(t, validationErr, &typeErr)
	assert.False(t, response.Allowed)
	require.NotNil(t, response.Result)
	assert.Equal(t, metav1.StatusFailure, response.Result.Status)
	assert.Equal(t, metav1.StatusReasonInternalError, response.Result.Reason)
	assert.Equal(t, validationErr.Error(), response.Result.Message)
	require.NotNil(t, response.Result.Details)
	require.Len(t, response.Result.Details.Causes, 1)
	assert.Equal(t, validationErr.Error(), response.Result.Details.Causes[0].Message)
}

func serveReview(t *testing.T, mux *http.ServeMux, fixture admissionv1.AdmissionReview) *admissionv1.AdmissionResponse {
	t.Helper()
	var body bytes.Buffer
	require.NoError(t, json.NewEncoder(&body).Encode(fixture))
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/test", &body))
	require.Equal(t, http.StatusOK, recorder.Code)

	var result admissionv1.AdmissionReview
	require.NoError(t, json.NewDecoder(recorder.Body).Decode(&result))
	require.NotNil(t, result.Response)
	assert.Equal(t, fixture.Request.UID, result.Response.UID)
	return result.Response
}

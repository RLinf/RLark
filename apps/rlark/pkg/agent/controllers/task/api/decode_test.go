package api

import (
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

func TestDecodeParametersStrict(t *testing.T) {
	t.Parallel()

	parameters, err := DecodeParametersStrict[RayExecutionParametersV1](apiextensionsv1.JSON{Raw: []byte(`{"role":"head","prepare":{"inline":"echo ready"}}`)})
	if err != nil {
		t.Fatalf("DecodeParametersStrict() error = %v", err)
	}
	if parameters.Role != RayRoleHead || parameters.Prepare == nil || parameters.Prepare.Inline != "echo ready" {
		t.Fatalf("DecodeParametersStrict() = %#v", parameters)
	}
}

func TestDecodeParametersStrictRejectsInvalidInput(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"empty":          "",
		"unknown field":  `{"role":"head","unknown":true}`,
		"trailing value": `{"role":"head"} {"role":"worker"}`,
	}
	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := DecodeParametersStrict[RayExecutionParametersV1](apiextensionsv1.JSON{Raw: []byte(input)}); err == nil {
				t.Fatal("DecodeParametersStrict() error = nil")
			}
		})
	}
}

func TestDecodeBatchJobTTL(t *testing.T) {
	for _, raw := range []string{`{}`, `{"ttlSecondsAfterFinished":0}`, `{"ttlSecondsAfterFinished":7200}`} {
		t.Run(raw, func(t *testing.T) {
			parameters, err := DecodeParametersStrict[KubernetesBatchJobCarrierParametersV1](apiextensionsv1.JSON{Raw: []byte(raw)})
			if err != nil {
				t.Fatal(err)
			}
			if raw == `{}` {
				if parameters.TTLSecondsAfterFinished != nil {
					t.Fatal("omitted TTL must remain nil until compilation")
				}
			} else if parameters.TTLSecondsAfterFinished == nil || (raw == `{"ttlSecondsAfterFinished":0}` && *parameters.TTLSecondsAfterFinished != 0) || (raw == `{"ttlSecondsAfterFinished":7200}` && *parameters.TTLSecondsAfterFinished != 7200) {
				t.Fatalf("TTL not preserved: %v", parameters.TTLSecondsAfterFinished)
			}
		})
	}
	for _, raw := range []string{`{"ttlSecondsAfterFinished":"3600"}`, `{"ttlSecondsAfterFinished":1.5}`, `{"ttlSecondsAfterFinished":2147483648}`, `{"ttlSecondsAfterFinished":0,"unknown":true}`} {
		if _, err := DecodeParametersStrict[KubernetesBatchJobCarrierParametersV1](apiextensionsv1.JSON{Raw: []byte(raw)}); err == nil {
			t.Fatalf("invalid TTL parameters accepted: %s", raw)
		}
	}
}

func TestDecodeBatchJobParametersRejectsReplicas(t *testing.T) {
	t.Parallel()
	if _, err := DecodeParametersStrict[KubernetesBatchJobCarrierParametersV1](apiextensionsv1.JSON{Raw: []byte(`{"replicas":3}`)}); err == nil {
		t.Fatal("BatchJob parameters must reject replicas; use completions")
	}
}

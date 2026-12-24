package service

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSanitizeManagedMihomoDetailDropsCredentialsAndURLs(t *testing.T) {
	cases := []struct {
		name   string
		input  string
		outHas string
		outNot []string
	}{
		{"password", "listen failed password=topsecret", managedMihomoRedactedMarker, []string{"topsecret"}},
		{"url", "fetching https://user:pass@sub.example/x failed", managedMihomoRedactedMarker, []string{"user:pass@sub.example"}},
		{"token", "authorization: Bearer abc123 rejected", managedMihomoRedactedMarker, []string{"Bearer abc123"}},
		{"secret", "secret s3cr3t rejected", managedMihomoRedactedMarker, []string{"s3cr3t"}},
		{"empty lines", "\n\npanic: duplicate proxy name\n", "duplicate proxy name", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := SanitizeManagedMihomoDetail(tc.input)
			assert.Contains(t, out, tc.outHas)
			for _, forbidden := range tc.outNot {
				assert.NotContains(t, out, forbidden)
			}
		})
	}
}

func TestManagedMihomoReasonOfKeepsTypedReasonAndClassifiesOthers(t *testing.T) {
	typed := NewManagedMihomoError(ManagedMihomoReason{
		Code: ManagedMihomoReasonProcessExited, Detail: "exit status 1", Exit: 1,
	}, ErrManagedMihomoExited)
	assert.True(t, errors.Is(typed, ErrManagedMihomoExited))
	reason := ManagedMihomoReasonOf(typed)
	assert.Equal(t, ManagedMihomoReasonProcessExited, reason.Code)
	assert.Equal(t, 1, reason.Exit)

	generic := ManagedMihomoReasonOf(ErrMihomoSync)
	assert.Equal(t, ManagedMihomoReasonConfigRejected, generic.Code)
	assert.Equal(t, ManagedMihomoReason{}, ManagedMihomoReasonOf(nil))
}

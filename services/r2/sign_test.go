package r2

import (
	"net/http"
	"testing"
	"time"
)

// TestSignURL signs what others have: the example of AWS's guide to signing a query, and a key full of what needs escaping as the AWS CLI's presign signs it for R2.
func TestSignURL(t *testing.T) {
	path, err := linkPath("tmp/été/a+b (50%)? #3.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		key                    S3Key
		endpoint, path, region string
		at                     time.Time
		life                   time.Duration
		want                   string
	}{
		{S3Key{"AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}, "https://examplebucket.s3.amazonaws.com", "/test.txt", "us-east-1", time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC), 24 * time.Hour,
			"https://examplebucket.s3.amazonaws.com/test.txt?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=AKIAIOSFODNN7EXAMPLE%2F20130524%2Fus-east-1%2Fs3%2Faws4_request&X-Amz-Date=20130524T000000Z&X-Amz-Expires=86400&X-Amz-SignedHeaders=host&X-Amz-Signature=aeeed9bbccd4d02ee5c0109b86d86835f995330da4c265957d157751f604d404"},
		{S3Key{"0123456789abcdef0123456789abcdef", "2a97516c354b68848cdbd8f54a226a0a55b21ed138e207ad6c5cbb9c00aa5aea"}, Endpoint("023e105f4ecef8ad9ca31a8372d0c353", "eu"), "/acme-assets" + path, "auto", time.Date(2026, 12, 26, 1, 8, 50, 0, time.UTC), time.Hour,
			"https://023e105f4ecef8ad9ca31a8372d0c353.eu.r2.cloudflarestorage.com/acme-assets/tmp/%C3%A9t%C3%A9/a%2Bb%20%2850%25%29%3F%20%233.txt?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=0123456789abcdef0123456789abcdef%2F20261226%2Fauto%2Fs3%2Faws4_request&X-Amz-Date=20261226T010850Z&X-Amz-Expires=3600&X-Amz-SignedHeaders=host&X-Amz-Signature=6b5075571c8ae13c8d2b210d877fd18362e4164dc38204ae8a575a6bce555a09"},
	} {
		// The zone the clock shows does not matter.
		if got := signURL(c.key, http.MethodGet, c.endpoint, c.path, c.region, c.at.In(time.FixedZone("", 9*3600)), c.life); got != c.want {
			t.Errorf("signed\n%s, not\n%s", got, c.want)
		}
	}
}

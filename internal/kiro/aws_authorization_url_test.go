package kiro

import "testing"

func TestTrustedAWSAuthorizationURL(t *testing.T) {
	for _, raw := range []string{
		"https://us-east-1.signin.aws/platform/authorize?user_code=TEST",
		"https://eu-central-1.signin.aws/platform/authorize",
		"https://view.awsapps.com/start/#/device",
		"https://oidc.us-east-1.amazonaws.com/authorize",
	} {
		if !trustedAWSURL(raw) {
			t.Errorf("rejected AWS authorization URL %q", raw)
		}
	}
	for _, raw := range []string{
		"http://us-east-1.signin.aws/platform/authorize",
		"https://us-east-1.signin.aws.evil.example/platform/authorize",
		"https://evil.example/?next=https://us-east-1.signin.aws",
		"https://user@us-east-1.signin.aws/platform/authorize",
		"https://us-east-1.signin.aws:8443/platform/authorize",
		"https://evil.us-east-1.signin.aws/platform/authorize",
		"https://signin.aws/platform/authorize",
		"https://not-a-region.signin.aws/platform/authorize",
	} {
		if trustedAWSURL(raw) {
			t.Errorf("accepted untrusted authorization URL %q", raw)
		}
	}
}

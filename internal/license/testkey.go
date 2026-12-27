//go:build licensetest

package license

// This file is compiled only with -tags licensetest, which the Playwright
// suite (make dashboard-e2e) and nothing else uses. It makes a binary trust two
// throwaway keys, so the dashboard suite can run a real server with a license
// without the licensor's signing key. Their private halves were discarded after each
// signed one license key:
//
//   - e2e-test signed testdata/e2e-license.key (Enterprise, no feature list, 10 nodes,
//     no device number, expires in 2126). It is what a key that was issued before
//     managed devices looks like, and must not gain them;
//   - e2e-test-2 signed testdata/e2e-devices.key (the same with 5 devices). Five is
//     small enough for a test to reach the limit.
//
// A release build never carries this file: TestDefaultBuildTrustsNoTestKey.

func init() {
	testKeys = Keyring{}
	for kid, key := range map[string]string{
		"e2e-test":   "RbzaQR8cNwJyeKs5uS9TJ7+iUQ0Flu1yge2RgHQlWjs=",
		"e2e-test-2": "U4zIMjYUZxXpE/hVbH7K+rohQ2fo+l8AajHDJVlVm4g=",
	} {
		pub, err := ParsePublicKey(key)
		if err != nil {
			panic(err)
		}
		testKeys[kid] = pub
	}
}

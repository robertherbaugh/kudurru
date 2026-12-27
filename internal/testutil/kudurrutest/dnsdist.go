package kudurrutest

// DnsdistImage is the dnsdist program that the opt-in live edge suites run
// in a private Docker daemon (TestConsoleLiveSupervisor,
// TestManagedCacheLivePinnedTransition, TestRunServeRemoteEdge*,
// TestRunServeManagedEdgePinnedDaemonRestart, TestRunServeManagedEdgePinnedDaemonFollower,
// TestRunServeEdgeClientIDLiveDnsdist, TestRunServeTracingLiveDnsdist,
// TestRunServeUniFiHostnamePolicyLifecycle and TestDevicesLiveDnsdist). It is the upstream image of the
// FROM line in images/dnsdist/Dockerfile, by registry digest, so any machine
// can pull the same bytes (D383). The suites start it with --entrypoint
// dnsdist and never use the kudurru supervisor of the release image.
// TestSupervisorVersions (deploy/release_test.go) fails when Dependabot
// moves the FROM line and this constant stays behind.
const DnsdistImage = "powerdns/dnsdist-21:2.1.4@sha256:ec1347acec79e331b70516ca34a97f19f9f7e193fdd0010431278a9c21817d23"

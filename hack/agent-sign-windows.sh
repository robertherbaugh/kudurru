#!/usr/bin/env bash
# Sign the Windows programs and installers of the Kudurru Agent with Azure Artifact
# Signing (dev-docs/device-agent.md 15.3). It runs on Linux, only in the signing job of a
# release:
#
#   hack/agent-sign-windows.sh kudurru-agent.exe kudurru-agent-tray.exe
#   hack/agent-sign-windows.sh kudurru-agent_1.2.3_windows_x64.msi
#
# The order of a release is: the programs, then build-msi.sh, then the installers.
#
# Without credentials it signs nothing, puts _unsigned before the extension of each file
# and succeeds: those files are preview builds, and the publish job refuses them as soon as
# signing is enabled. With some of the credentials but not all it changes nothing and fails.
#
# Credentials, all from the environment:
#
#   AZURE_TENANT_ID, AZURE_CLIENT_ID   the identity that may sign
#   AZURE_CLIENT_SECRET                its secret; not needed in a GitHub job with the
#                                      permission "id-token: write", which proves itself
#   AZURE_SIGNING_ENDPOINT             such as https://eus.codesigning.azure.net
#   AZURE_SIGNING_ACCOUNT, AZURE_SIGNING_PROFILE
#
# Exit codes: 0 all files are signed, or all are marked _unsigned; 1 something failed or
# the credentials are not complete; 2 wrong use.
#
# Needs bash and coreutils; to sign also curl, jq and Java 11 or later.
set -euo pipefail

# jsign, Apache-2.0. The sum is the one of the release on GitHub and of Maven Central.
jsign_url=https://github.com/ebourg/jsign/releases/download/7.7/jsign-7.7.jar
jsign_sha256=61045bff112a523422fc0a8aa90b45c3606666608ad07b180809adc25dea4db1

die() {
	echo "agent-sign-windows: $*" >&2
	exit 1
}

usage() {
	echo "usage: $0 FILE.exe|FILE.msi..." >&2
	exit 2
}

[ $# -gt 0 ] || usage
for file in "$@"; do
	case $file in
	-*) usage ;;
	*.exe | *.msi) [ -f "$file" ] || die "$file does not exist" ;;
	*) usage ;;
	esac
done

# An empty variable is a missing one: that is how a workflow passes a secret it lacks.
present=() missing=()
for name in AZURE_TENANT_ID AZURE_CLIENT_ID AZURE_SIGNING_ENDPOINT AZURE_SIGNING_ACCOUNT AZURE_SIGNING_PROFILE; do
	if [ -n "${!name:-}" ]; then present+=("$name"); else missing+=("$name"); fi
done
if [ -n "${AZURE_CLIENT_SECRET:-}" ]; then present+=(AZURE_CLIENT_SECRET); fi

if [ ${#present[@]} -eq 0 ]; then
	echo "not signed: no credentials"
	for file in "$@"; do
		case ${file##*/} in
		*_unsigned.???) echo "$file" ;;
		*)
			marked=${file%.*}_unsigned.${file##*.}
			mv -- "$file" "$marked"
			echo "$marked"
			;;
		esac
	done
	exit 0
fi
[ ${#missing[@]} -eq 0 ] || die "some credentials are set, but these are missing: ${missing[*]}"
if [ -z "${AZURE_CLIENT_SECRET:-}" ] && { [ -z "${ACTIONS_ID_TOKEN_REQUEST_URL:-}" ] || [ -z "${ACTIONS_ID_TOKEN_REQUEST_TOKEN:-}" ]; }; then
	die "the identity has no proof: set AZURE_CLIENT_SECRET, or give the job \"id-token: write\""
fi
[[ $AZURE_TENANT_ID =~ ^[0-9A-Za-z.-]+$ ]] || die "AZURE_TENANT_ID is no identifier"
[[ $AZURE_SIGNING_ENDPOINT =~ ^https://[0-9a-z.-]+/?$ ]] || die "AZURE_SIGNING_ENDPOINT is no https address of a host"
for tool in curl jq java; do
	command -v "$tool" >/dev/null || die "$tool is missing"
done

umask 077
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

ask() { curl --silent --show-error --fail --proto '=https' --tlsv1.2 --max-time 60 --retry 3 "$@"; }

ask --location --output "$work/jsign.jar" "$jsign_url" || die "jsign could not be loaded"
echo "$jsign_sha256  $work/jsign.jar" | sha256sum --check --status - || die "jsign has another checksum than the pinned one"

# Secrets go through files that only this user reads, never through a command line.
form=(--data-urlencode "client_id=$AZURE_CLIENT_ID" --data-urlencode "scope=https://codesigning.azure.net/.default" --data-urlencode grant_type=client_credentials)
if [ -n "${AZURE_CLIENT_SECRET:-}" ]; then
	printf %s "$AZURE_CLIENT_SECRET" >"$work/proof"
	form+=(--data-urlencode "client_secret@$work/proof")
else
	printf 'Authorization: Bearer %s\n' "$ACTIONS_ID_TOKEN_REQUEST_TOKEN" >"$work/header"
	ask --header "@$work/header" "$ACTIONS_ID_TOKEN_REQUEST_URL&audience=api%3A%2F%2FAzureADTokenExchange" |
		jq --join-output --exit-status '.value | strings' >"$work/proof" || die "GitHub gave no token for this job"
	form+=(--data-urlencode "client_assertion@$work/proof")
	form+=(--data-urlencode client_assertion_type=urn:ietf:params:oauth:client-assertion-type:jwt-bearer)
fi
JSIGN_TOKEN=$(ask "${form[@]}" "https://login.microsoftonline.com/$AZURE_TENANT_ID/oauth2/v2.0/token" |
	jq --raw-output --exit-status '.access_token | strings') || die "Azure gave no token for this identity"
export JSIGN_TOKEN

# The certificates live for three days, so the time stamp is what keeps a signature valid.
for file in "$@"; do
	java -jar "$work/jsign.jar" --storetype TRUSTEDSIGNING \
		--keystore "$AZURE_SIGNING_ENDPOINT" --storepass env:JSIGN_TOKEN \
		--alias "$AZURE_SIGNING_ACCOUNT/$AZURE_SIGNING_PROFILE" \
		--name "Kudurru Agent" --url https://kudurru.io \
		--tsaurl http://timestamp.acs.microsoft.com/ --tsmode RFC3161 --tsretries 3 --tsretrywait 10 \
		--replace "$file" || die "$file was not signed"
	echo "$file"
done

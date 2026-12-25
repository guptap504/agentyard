package layer

import "strings"

// DownloadFailed starts the line a build or a fill prints for a download
// that failed for good, in the words of Retry's curl.
const DownloadFailed = "agentyard: couldn't download "

// Retry has every curl after it, in a script run as root, try a download
// again that was cut off or stalled, or that its server was too busy for:
// init steps' and recipes' own, and those of the installers they run. A
// build is minutes of work, and one lost connection ended it. No
// template's or layer's hash has it: it's no input of theirs, only how
// what's in them is fetched.
//
// It's a script in front of the curl there is. What curl writes to its
// output is held back until it has all of it, as a pipe (curl | tar) can't
// take a second try after half a first. A curl that sends something, or
// may read its input, runs as it is. An image with a curl of its own in
// /usr/local/bin keeps that, without this. RetryEnd takes it away again.
const Retry = `# A download that is cut off is tried again.
if curl=$(command -v curl) && [ "$curl" != /usr/local/bin/curl ] && [ ! -e /usr/local/bin/curl ] && [ -w /usr/local/bin ]; then
  { echo '#!/bin/sh'; echo "curl=$curl"; cat <<'AGENTYARD_EOF'; } > /usr/local/bin/curl
` + retryCurl + `AGENTYARD_EOF
  chmod 755 /usr/local/bin/curl
fi
`

// RetryEnd takes Retry's curl away: a template hasn't got it.
const RetryEnd = `if grep -q agentyard-retry /usr/local/bin/curl 2>/dev/null; then rm -f /usr/local/bin/curl; fi
`

const retryCurl = `# agentyard-retry: while a template or a layer is made only.
urls=
for a in "$@"; do
  case $a in
  *://*) urls="$urls $(printf %s "$a" | sed -E 's#//[^/@]*@#//#; s#[?].*##')" ;;
  --data*|--form*|--json*|--upload-file*|--request*|--config*) exec "$curl" "$@" ;;
  --*) ;;
  -*[dFTXK]*) exec "$curl" "$@" ;;
  esac
done
out=$(mktemp) && err=$(mktemp) || exec "$curl" "$@"
trap 'rm -f "$out" "$err"' EXIT
n=1
for wait in ${AGENTYARD_RETRY_WAITS-3 10 30} end; do
  code=0
  "$curl" --connect-timeout 30 --speed-limit 1 --speed-time 60 "$@" >"$out" 2>"$err" || code=$?
  cat "$err" >&2
  [ "$code" != 0 ] || break
  why=$(grep '^curl: ' "$err" | tail -1)
  : "${why:=curl: ($code)}"
  case $code in
  5|6|7|16|18|28|35|52|55|56|92|95|96) ;;
  22) case $why in *' 408'*|*' 429'*|*' 5'[0-9][0-9]*) ;; *) wait=end ;; esac ;;
  *) wait=end ;;
  esac
  if [ "$wait" = end ]; then
    tries=; [ "$n" = 1 ] || tries=" ($n tries)"
    echo "agentyard: couldn't download${urls:- something}$tries: $why" >&2
    exit "$code"
  fi
  n=$((n + 1))
  echo "agentyard: trying again in $wait s: $why" >&2
  sleep "$wait"
done
cat "$out"
`

// FailedDownload is what line says of a download that failed for good, ""
// for any other line of a build's output.
func FailedDownload(line string) string {
	if _, what, ok := strings.Cut(line, DownloadFailed); ok {
		return "couldn't download " + what
	}
	return ""
}

# sunflake-ask: the installer's break-glass agent.
#
# One OpenAI-compatible conversation over curl and jq -- no dependencies
# beyond what the ISO already carries. The API key is typed at the prompt
# (read -s) and handed to curl through stdin as a config header, so it never
# appears in argv, in the environment, or on disk. The endpoint is not
# configured anywhere: pass it with --url (or set SUNFLAKE_API_URL at the
# prompt's prompt), since which model to reach is decided on the machine.
#
#   sunflake-ask --url https://.../v1 --model some-model
#   sunflake-ask --url ... --model ... --log 200      # attach the install log
#   sunflake-ask --url ... --model ... --run          # offer to run code blocks
#
# Commands in a ```sh block are run only after a y/N confirmation, one block
# at a time, and never when stdin is not a terminal.
set -euo pipefail

url="${SUNFLAKE_API_URL:-}"
model="${SUNFLAKE_MODEL:-}"
log_lines=0
allow_run=0
install_log="${SUNFLAKE_INSTALL_LOG:-/run/sunflake/install.log}"

usage() {
  cat <<'EOF'
usage: sunflake-ask --url URL --model MODEL [--log N] [--run]
  --url URL    the OpenAI-compatible base URL (…/v1)
  --model M    the model id
  --log N      include the last N lines of /run/sunflake/install.log
  --run        offer to run ```sh blocks the model returns (y/N each)
Type /exit to leave, /clear to forget the conversation.
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --url) url="$2"; shift 2 ;;
    --model) model="$2"; shift 2 ;;
    --log) log_lines="$2"; shift 2 ;;
    --run) allow_run=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; exit 2 ;;
  esac
done

[ -n "$url" ] || { echo "sunflake-ask: no --url (the endpoint is not configured by default)" >&2; exit 2; }
[ -n "$model" ] || { echo "sunflake-ask: no --model" >&2; exit 2; }

printf 'API key (not echoed): '
IFS= read -rs key
printf '\n'

history='[]'   # [{role, content}, ...] as JSON
add() { history=$(jq -c --arg r "$1" --arg c "$2" '. + [{role: $r, content: $c}]' <<<"$history"); }

say() { add assistant "$1"; printf '\n%s\n\n' "$1"; }

while true; do
  printf '> '
  IFS= read -r line || exit 0
  case "$line" in
    /exit) exit 0 ;;
    /clear) history='[]'; echo "(conversation cleared)"; continue ;;
  esac
  prompt="$line"
  if [ "$log_lines" -gt 0 ] && [ -r "$install_log" ]; then
    prompt="$line

The tail of $install_log:

$(tail -n "$log_lines" "$install_log")"
  fi
  add user "$prompt"
  body=$(jq -cn --arg m "$model" --argjson h "$history" '{model: $m, messages: $h}')
  reply=$(
    printf 'header = "Authorization: Bearer %s"\nheader = "Content-Type: application/json"\ndata = %s\n' \
      "$key" "$(jq -Rs . <<<"$body")" \
    | curl -sS --config - "$url/chat/completions"
  ) || { echo "curl failed" >&2; continue; }
  content=$(jq -r '.choices[0].message.content // empty' <<<"$reply" 2>/dev/null) \
    || { echo "unexpected reply:" >&2; printf '%s\n' "$reply" >&2; continue; }
  if [ -z "$content" ]; then echo "empty reply:" >&2; printf '%s\n' "$reply" >&2; continue; fi
  say "$content"

  # ```sh blocks, offered one at a time.
  [ "$allow_run" -eq 1 ] && [ -t 0 ] || continue
  awk '/^```sh/{f=1;next} /^```/{if(f)printf "%c", 0;f=0;next} f' <<<"$content" \
  | while IFS= read -r -d '' block; do
      [ -n "$block" ] || continue
      printf '\nrun this?\n%s\ny/N: ' "$block"
      # stdin here is the awk pipe, not the terminal: ask /dev/tty.
      IFS= read -r answer </dev/tty || answer=n
      case "$answer" in [yY]*) ( set -x; eval "$block" ) ;; esac
    done
done

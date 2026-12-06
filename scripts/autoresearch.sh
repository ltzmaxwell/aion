#!/usr/bin/env bash
# Non-Stopping Outer Watchdog Runner for Aion Autonomous Research
# Restarts fresh agent sessions with persistent disk memory until eval/verify.sh --milestone exits 0.
#
# Examples:
#   AGENT_CMD='claude -p --dangerously-skip-permissions' ./scripts/autoresearch.sh
#   AGENT_CMD='codex exec --full-auto'                   ./scripts/autoresearch.sh
#   AGENT_CMD='gemini -p --yolo'                         ./scripts/autoresearch.sh

set -euo pipefail

AGENT_CMD="${AGENT_CMD:-gemini -p --yolo}"
MAX_SESSIONS="${MAX_SESSIONS:-0}"       # 0 = run indefinitely until milestone is met
SLEEP_BETWEEN="${SLEEP_BETWEEN:-5}"
LOG_DIR="${LOG_DIR:-.autoresearch_logs}"

mkdir -p "$LOG_DIR"
SESSION=0

build_prompt() {
  cat <<EOF
You are resuming the autonomous, non-stopping Aion language research loop.
Follow program.md strictly. Do NOT pause or ask the user any questions.
Keep iterating until ./eval/verify.sh --milestone exits 0.

=== MILESTONE.md ===
$(cat MILESTONE.md)

=== LEARNINGS.md ===
$(cat LEARNINGS.md)

=== RECENT results.tsv (last 25 rows) ===
$(tail -n 25 results.tsv)

=== program.md ===
$(cat program.md)
EOF
}

echo "[watchdog] Starting Aion autoresearch loop"
echo "[watchdog] AGENT_CMD: $AGENT_CMD"

while ! ./eval/verify.sh --milestone; do
  SESSION=$((SESSION + 1))
  if [[ "$MAX_SESSIONS" -gt 0 && "$SESSION" -gt "$MAX_SESSIONS" ]]; then
    echo "[watchdog] Reached MAX_SESSIONS=$MAX_SESSIONS before milestone was met."
    exit 1
  fi

  STAMP=$(date +"%Y%m%d_%H%M%S")
  SESSION_LOG="$LOG_DIR/session_${SESSION}_${STAMP}.log"
  echo "[watchdog] Session #$SESSION starting at $STAMP (log: $SESSION_LOG)"

  PROMPT_TEXT="$(build_prompt)"

  set +e
  echo "$PROMPT_TEXT" | eval "$AGENT_CMD" > "$SESSION_LOG" 2>&1
  EXIT_CODE=$?
  set -e

  echo "[watchdog] Session #$SESSION exited with code $EXIT_CODE. Checking milestone..."

  if grep -q "PAUSE_NEEDED:" LEARNINGS.md; then
    echo "[watchdog] Architectural pause requested in LEARNINGS.md. Stopping for human review."
    exit 2
  fi

  if ./eval/verify.sh --milestone; then
    break
  fi

  sleep "$SLEEP_BETWEEN"
done

TAG="milestone/$(date +%Y%m%d_%H%M%S)"
echo "[watchdog] MILESTONE MET! Tagging current commit as $TAG"
git tag -a "$TAG" -m "Aion milestone reached" 2>/dev/null || true
./eval/verify.sh

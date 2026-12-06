#!/usr/bin/env bash
# Aion Continuous Multi-Day Autopilot (runs days & nights until North Star or PAUSE_NEEDED)
# Loops autonomously across milestones:
#   1. Runs ./scripts/autoresearch.sh (Worker) until current MILESTONE.md passes.
#   2. Logs the completed milestone to OVERNIGHT_REPORT.md.
#   3. Runs a strictly separated Architect pass (architect_prompt.md) to lock M<N+1>
#      on a fresh branch autoresearch/m<N+1> with anti-regression + non-triviality guards.
#   4. Hands off immediately back to ./scripts/autoresearch.sh for M<N+1>.
#
# Stops ONLY on:
#   - PAUSE_NEEDED: <reason> in LEARNINGS.md (significant decision needing human input)
#   - NORTH_STAR_REACHED in OVERNIGHT_REPORT.md / LEARNINGS.md
#   - Optional MAX_HOURS / MAX_MILESTONES (both default to 0 = unlimited)
#
# Usage:
#   caffeinate -i env AGENT_CMD='claude -p --dangerously-skip-permissions' ./scripts/overnight.sh

set -euo pipefail

export AGENT_CMD="${AGENT_CMD:-gemini -p --yolo}"
MAX_MILESTONES="${MAX_MILESTONES:-0}"   # 0 = unlimited
MAX_HOURS="${MAX_HOURS:-0}"             # 0 = unlimited (runs over days & nights)
SLEEP_BETWEEN="${SLEEP_BETWEEN:-15}"
MAX_BACKOFF="${MAX_BACKOFF:-300}"       # max 5 min backoff on transient API/rate-limit errors
MAX_LOGS="${MAX_LOGS:-100}"             # keep newest N logs so multi-day runs don't fill disk
LOG_DIR="${LOG_DIR:-.autoresearch_logs}"
REPORT_FILE="${REPORT_FILE:-OVERNIGHT_REPORT.md}"

mkdir -p "$LOG_DIR"
START_EPOCH=$(date +%s)
COMPLETED_COUNT=0
BACKOFF="$SLEEP_BETWEEN"

notify_mac() {
  local title="$1" msg="$2"
  osascript -e "display notification \"$msg\" with title \"$title\"" 2>/dev/null || true
}

prune_logs() {
  local count
  count=$(ls -1 "$LOG_DIR" 2>/dev/null | wc -l | tr -d ' ')
  if [[ "$count" -gt "$MAX_LOGS" ]]; then
    ls -1t "$LOG_DIR" | tail -n +"$((MAX_LOGS + 1))" | xargs -I{} rm -f "$LOG_DIR/{}" 2>/dev/null || true
  fi
}

check_limits_and_signals() {
  if grep -q "PAUSE_NEEDED:" LEARNINGS.md 2>/dev/null; then
    local reason
    reason=$(grep "PAUSE_NEEDED:" LEARNINGS.md | tail -n 1)
    echo "[autopilot] Significant decision needed: $reason"
    echo "- $(date '+%Y-%m-%d %H:%M:%S'): PAUSED for human decision — $reason" >> "$REPORT_FILE"
    notify_mac "Aion Autopilot Paused" "$reason"
    exit 2
  fi

  if grep -Eq "^NORTH_STAR_REACHED$" LEARNINGS.md 2>/dev/null; then
    echo "[autopilot] NORTH STAR REACHED! Stopping cleanly."
    echo "- $(date '+%Y-%m-%d %H:%M:%S'): NORTH_STAR_REACHED ($COMPLETED_COUNT milestones completed)." >> "$REPORT_FILE"
    notify_mac "Aion North Star Reached" "All milestones completed!"
    exit 0
  fi

  if [[ "$MAX_HOURS" -gt 0 ]]; then
    local now elapsed limit
    now=$(date +%s)
    elapsed=$((now - START_EPOCH))
    limit=$((MAX_HOURS * 3600))
    if [[ "$elapsed" -ge "$limit" ]]; then
      echo "[autopilot] Reached MAX_HOURS=${MAX_HOURS}h. Stopping cleanly."
      echo "- $(date '+%Y-%m-%d %H:%M:%S'): Stopped at MAX_HOURS=${MAX_HOURS}h ($COMPLETED_COUNT milestones)." >> "$REPORT_FILE"
      exit 0
    fi
  fi
}

parse_metric() {
  local text="$1" key="$2"
  echo "$text" | grep -E "^${key}=" | tail -n 1 | cut -d= -f2
}

build_architect_prompt() {
  local old_total="$1"
  cat <<EOF
You are running as the Architect inside scripts/autopilot.sh (continuous multi-day run).
Follow architect_prompt.md strictly. Do NOT pause or ask the user any questions unless a genuine major architectural decision requires changing a locked axiom in SPEC.md (in which case write \`PAUSE_NEEDED: <concise decision>\` in LEARNINGS.md and exit).
Current passing gate count (OLD_TOTAL) is ${old_total}. Keep all ${old_total} prior gates passing and add 2-4 new failing gates for the next milestone.

=== architect_prompt.md ===
$(cat architect_prompt.md)

=== ROADMAP.md ===
$(cat ROADMAP.md)

=== CURRENT MILESTONE.md ===
$(cat MILESTONE.md)

=== LEARNINGS.md ===
$(cat LEARNINGS.md)

=== RECENT results.tsv (last 15 rows) ===
$(tail -n 15 results.tsv)
EOF
}

echo "[autopilot] Starting Aion Continuous Multi-Day Autopilot"
echo "[autopilot] AGENT_CMD=$AGENT_CMD | MAX_HOURS=$MAX_HOURS (0=unlimited) | MAX_MILESTONES=$MAX_MILESTONES (0=unlimited)"

while true; do
  prune_logs
  check_limits_and_signals

  # Step 1: If current milestone is NOT yet met, run the Worker watchdog until it is
  if ! ./eval/verify.sh --milestone; then
    echo "[autopilot] Active milestone not yet met. Launching Worker (scripts/autoresearch.sh)..."
    set +e
    ./scripts/autoresearch.sh
    W_EXIT=$?
    set -e
    if [[ "$W_EXIT" -eq 2 ]]; then
      check_limits_and_signals
      exit 2
    elif [[ "$W_EXIT" -ne 0 ]]; then
      echo "[autopilot] Worker exited with $W_EXIT (transient error/rate limit). Backing off ${BACKOFF}s..."
      sleep "$BACKOFF"
      BACKOFF=$(( BACKOFF * 2 ))
      [[ "$BACKOFF" -gt "$MAX_BACKOFF" ]] && BACKOFF="$MAX_BACKOFF"
      continue
    fi
    BACKOFF="$SLEEP_BETWEEN"
  fi

  # Step 2: Current milestone is MET! Record in OVERNIGHT_REPORT.md
  VERIFY_OUT=$(./eval/verify.sh)
  OLD_TOTAL=$(parse_metric "$VERIFY_OUT" "TOTAL")
  OLD_PASSED=$(parse_metric "$VERIFY_OUT" "PASSED")
  COMPILE_MS=$(parse_metric "$VERIFY_OUT" "COMPILE_MS")
  TOK_S=$(parse_metric "$VERIFY_OUT" "TOK_PER_SEC")
  BRANCH=$(git rev-parse --abbrev-ref HEAD)
  HEAD_SHA=$(git rev-parse --short HEAD)
  TITLE=$(head -n 1 MILESTONE.md | sed 's/^# //')

  COMPLETED_COUNT=$((COMPLETED_COUNT + 1))
  echo "- $(date '+%Y-%m-%d %H:%M:%S') | \`$BRANCH\` (\`$HEAD_SHA\`) | **$TITLE** | \`$OLD_PASSED/$OLD_TOTAL\` | \`${COMPILE_MS}ms\` | \`${TOK_S:-n/a} tok/s\`" >> "$REPORT_FILE"
  echo "[autopilot] Completed #$COMPLETED_COUNT: $TITLE ($OLD_PASSED/$OLD_TOTAL)"

  if [[ "$MAX_MILESTONES" -gt 0 && "$COMPLETED_COUNT" -ge "$MAX_MILESTONES" ]]; then
    echo "[autopilot] Reached MAX_MILESTONES=$MAX_MILESTONES. Stopping cleanly."
    exit 0
  fi

  check_limits_and_signals

  # Step 3: Run Architect pass to lock the next milestone (with anti-regression & non-triviality guards)
  ARCH_OK=0
  for ATTEMPT in 1 2 3; do
    STAMP=$(date +"%Y%m%d_%H%M%S")
    ARCH_LOG="$LOG_DIR/architect_${STAMP}_try${ATTEMPT}.log"
    echo "[autopilot] Running Architect pass (attempt $ATTEMPT, log: $ARCH_LOG)..."

    ARCH_PROMPT="$(build_architect_prompt "$OLD_TOTAL")"
    set +e
    echo "$ARCH_PROMPT" | eval "$AGENT_CMD" > "$ARCH_LOG" 2>&1
    set -e

    check_limits_and_signals

    NEW_OUT=$(./eval/verify.sh)
    NEW_TOTAL=$(parse_metric "$NEW_OUT" "TOTAL")
    NEW_PASSED=$(parse_metric "$NEW_OUT" "PASSED")
    NEW_MET=$(parse_metric "$NEW_OUT" "MILESTONE_MET")

    echo "[autopilot] Architect check: OLD=$OLD_PASSED/$OLD_TOTAL -> NEW=$NEW_PASSED/$NEW_TOTAL (MILESTONE_MET=$NEW_MET)"

    if [[ -n "$NEW_TOTAL" && "$NEW_TOTAL" -gt "$OLD_TOTAL" && "$NEW_PASSED" -ge "$OLD_TOTAL" && "$NEW_PASSED" -lt "$NEW_TOTAL" && "$NEW_MET" == "false" ]]; then
      ARCH_OK=1
      BACKOFF="$SLEEP_BETWEEN"
      break
    fi

    echo "[autopilot] Architect guard failed (regression or 0 failing gates). Backing off ${BACKOFF}s..."
    sleep "$BACKOFF"
    BACKOFF=$(( BACKOFF * 2 ))
    [[ "$BACKOFF" -gt "$MAX_BACKOFF" ]] && BACKOFF="$MAX_BACKOFF"
  done

  if [[ "$ARCH_OK" -ne 1 ]]; then
    echo "[autopilot] Architect failed validation 3 times. Pausing for human decision."
    echo "- $(date '+%Y-%m-%d %H:%M:%S'): PAUSED — Architect failed anti-regression/non-triviality guard 3 times." >> "$REPORT_FILE"
    notify_mac "Aion Autopilot Paused" "Architect failed validation 3 times — needs your input."
    exit 3
  fi

  echo "[autopilot] Next milestone locked cleanly ($NEW_PASSED/$NEW_TOTAL). Handing off to Worker..."
  sleep "$SLEEP_BETWEEN"
done

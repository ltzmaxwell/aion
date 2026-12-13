#!/bin/sh
# C compiler wrapper enabling AddressSanitizer + UndefinedBehaviorSanitizer
# for Phase 2 memory-safety CI verification.
CC_BIN="${AION_REAL_CC:-}"
if [ -z "$CC_BIN" ]; then
  if command -v clang >/dev/null 2>&1; then
    CC_BIN="clang"
  else
    CC_BIN="gcc"
  fi
fi
args=""
for a in "$@"; do
  case "$a" in
    -O2) args="$args -O1" ;;
    *) args="$args \"$a\"" ;;
  esac
done
eval "exec \"$CC_BIN\" -fsanitize=address,undefined -fno-omit-frame-pointer -g $args"

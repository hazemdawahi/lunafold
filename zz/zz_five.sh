#!/bin/bash
# zz_five.sh with|without <seed>...: each three times with a look at the files after each step
set +e
how=$1; shift
if [ "$how" = without ]; then git apply -R zz_fix.patch || { echo "the patch does not go back"; exit 1; }; fi
git diff --stat HEAD -- app/internal/sync/*.go | tail -6
bash zz_look.sh "$@"
echo "RESULT 0"; exit 0

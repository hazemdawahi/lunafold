#!/bin/bash
# what each machine plays
case $1 in
with) STORY_NOT=anew bash zz_play.sh . $2 $3 60 1700 ;;
without) git apply -R zz_fix.patch && git diff --stat | tail -1; STORY_NOT=anew bash zz_play.sh . $2 $3 60 1700 ;;
esac
! grep -q '^    --- FAIL' /tmp/all.txt

# the computers of the tale on this Mac's own disk, which folds names; the server and all temporary folders on one that keeps capitals
set -e
hdiutil create -quiet -size 4g -type SPARSE -fs "Case-sensitive APFS" -volname tale /tmp/tale
hdiutil attach -quiet /tmp/tale.sparseimage
mkdir -p /tmp/talefold /Volumes/tale/t; touch /tmp/talefold/a; [ -e /tmp/talefold/A ] && echo "FOLDS with apfs"; rm /tmp/talefold/a
touch /Volumes/tale/t/a; [ -e /Volumes/tale/t/A ] && { echo "NO SENSITIVE DISK"; exit 3; }; rm /Volumes/tale/t/a

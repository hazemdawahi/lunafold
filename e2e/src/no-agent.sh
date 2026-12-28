#!/bin/sh
# Stands where an agent would start in a run without sessions of our own (`sessions: "off"` in stack.ts), where none may:
# a start leaves a line with its folder in the file that is the first argument, and ends.
printf '%s\n' "$PWD" >> "$1"
exit 1

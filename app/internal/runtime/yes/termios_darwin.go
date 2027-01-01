package yes

import "golang.org/x/sys/unix"

// The set drops what was typed before the question, so nobody types into it ahead.
const getTermios, setTermios = unix.TIOCGETA, unix.TIOCSETAF

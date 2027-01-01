# Runs a program in a terminal of its own, as one that a person sits at (src/terminal.ts, src/trust.ts): terminal.py <base> <program> <args...>
# Its stdin, stdout and stderr stay what they are, and so does node's channel. What the program writes to /dev/tty comes into
# <base>.screen, and what the test writes to the end of <base>.typed is typed there. It ends as the program ends.
import fcntl, os, pty, select, signal, sys, termios

base, argv = sys.argv[1], sys.argv[2:]
master, slave = pty.openpty()
child = os.fork()
if child == 0:
    os.setsid()
    fcntl.ioctl(slave, termios.TIOCSCTTY, 0)
    os.execvp(argv[0], argv)
for s in (signal.SIGTERM, signal.SIGINT):
    signal.signal(s, lambda n, _: os.kill(child, n))

with open(base + ".screen", "ab", 0) as screen, open(base + ".typed", "rb", 0) as typed:

    def shown(wait):
        if not select.select([master], [], [], wait)[0]:
            return False
        text = os.read(master, 65536)
        screen.write(text)
        return text != b""  # a Mac takes the terminal away when its program ends: from then on each read gives nothing

    status = None
    while status is None:
        shown(0.03)
        keys = typed.read()
        if keys:
            os.write(master, keys)
        pid, st = os.waitpid(child, os.WNOHANG)
        if pid:
            status = st
    while shown(0):
        pass
if os.WIFSIGNALED(status):
    signal.signal(os.WTERMSIG(status), signal.SIG_DFL)
    os.kill(os.getpid(), os.WTERMSIG(status))
os._exit(os.waitstatus_to_exitcode(status))

# Runs one command in a terminal of its own (a pseudo-terminal) and plays the person in front of it.
#
#   python3 person.py < request.json > result.json
#
# request: {"argv": [...], "env": {...}, "columns": 80, "rows": 24, "seconds": 60, "steps": [
#   {"after": "<text>", "send": "<keys>"}         once the text stands there: press keys,
#   {"after": "<text>", "size": [80, 40]}         pull the window to another size,
#   {"after": "<text>", "signal": "SIGTERM"},     send a signal to the program that printed "pid <number>",
#   {"after": "<text>", "close": true}]}          or close the window
# result: {"pieces": ["<what was printed before the first step>", ...], "status": 0}: one piece more than steps done
import fcntl, json, os, pty, re, select, signal, struct, sys, termios, time

request = json.load(sys.stdin)
steps = request["steps"]
end = time.time() + request["seconds"]


def resize(columns, rows):
    fcntl.ioctl(screen, termios.TIOCSWINSZ, struct.pack("HHHH", rows, columns, 0, 0))


# The window has its size before the program starts: the child waits for a byte.
ready, go = os.pipe()
pid, screen = pty.fork()
if pid == 0:
    os.close(go)
    os.read(ready, 1)
    os.close(ready)
    os.execvpe(request["argv"][0], request["argv"], request["env"])
os.close(ready)
resize(request["columns"], request["rows"])
os.write(go, b"!")
os.close(go)

pieces = [b""]
seen = 0


def read(seconds):
    """Reads for a moment; False when the program is gone, and its terminal with it."""
    until = time.time() + seconds
    while time.time() < until:
        if not select.select([screen], [], [], 0.02)[0]:
            continue
        try:
            data = os.read(screen, 65536)
        except OSError:
            return False
        if not data:
            return False
        pieces[-1] += data
    return True


while time.time() < end and read(0.05):
    done = len(pieces) - 1
    if done == len(steps):
        continue
    step = steps[done]
    after = step["after"].encode()
    at = pieces[-1].find(after)
    if at < 0:
        continue
    # A person needs a moment to see it.
    read(0.15)
    if "size" in step:
        resize(*step["size"])
    if "send" in step:
        os.write(screen, step["send"].encode())
    if "signal" in step:
        os.kill(int(re.findall(rb"pid (\d+)", b"".join(pieces))[-1]), getattr(signal, step["signal"]))
    pieces.append(b"")
    if step.get("close"):
        os.close(screen)
        break

status = None
while status is None:
    done, code = os.waitpid(pid, os.WNOHANG)
    if done:
        status = os.WEXITSTATUS(code) if os.WIFEXITED(code) else -os.WTERMSIG(code)
    elif time.time() > end:
        os.killpg(pid, signal.SIGKILL)
        end += 5
    else:
        time.sleep(0.02)
json.dump({"pieces": [piece.decode("utf-8", "replace") for piece in pieces], "status": status}, sys.stdout)

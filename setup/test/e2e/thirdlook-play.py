"""Third look at D-1768: the packed setup stands first on the PATH, as with nvm, and hands a command on. Run on one Linux machine."""
import fcntl, hashlib, json, os, pty, select, shutil, signal, subprocess, sys, termios, time
W = os.environ["LF_PLAY"]; HOME = W + "/a home"; G = W + "/global/bin"; BIN = HOME + "/.lunafold/bin"
REAL = W + "/real-lunafold"; SETUP = G + "/lunafold"
os.makedirs(BIN, exist_ok=True); os.makedirs(W + "/secrets", exist_ok=True)
env = {**os.environ, "HOME": HOME, "PATH": G + ":" + BIN + ":" + os.environ["PATH"], "NO_COLOR": "1", "LUNAFOLD_TEST_HOOKS": "1", "LUNAFOLD_TEST_SECRETS_DIR": W + "/secrets"}
for k in list(env):
    if k.startswith("npm_") or k in ("CI", "GITHUB_ACTIONS"): env.pop(k)
bad = []
def say(name, ok, more=""):
    print(("ok   " if ok else "RED  ") + name + (" | " + str(more)[:400] if more != "" else ""), flush=True)
    if not ok: bad.append(name)
def put(text, mode=0o755):
    p = BIN + "/lunafold"
    if os.path.lexists(p): os.unlink(p)
    open(p, "w").write(text); os.chmod(p, mode)
def run(args, **kw):
    t = kw.pop("timeout", 60)
    p = subprocess.Popen(args, env=env, cwd=W, stdin=kw.pop("stdin", subprocess.DEVNULL if "input" not in kw else subprocess.PIPE), stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)
    try: o, e = p.communicate(kw.get("input"), timeout=t)
    except subprocess.TimeoutExpired:
        os.killpg(p.pid, 9); o, e = p.communicate(); return -999, o, e
    return p.returncode, o, e

STAND = "#!" + sys.executable + """
import hashlib, json, os, signal, sys, time
a = sys.argv[1:]
w = a[0]
if w == "words": print(json.dumps(a)); sys.exit(int(a[1]))
if w == "reads":
    d = sys.stdin.buffer.read(); print(len(d), hashlib.sha256(d).hexdigest()); sys.exit(0)
if w == "writes":
    sys.stdout.buffer.write(b"x" * 5_000_000); sys.stdout.flush(); sys.exit(0)
if w == "dies": os.kill(os.getpid(), int(a[1])); time.sleep(5)
if w == "asks":
    print("tty", *[os.isatty(i) for i in (0, 1, 2)], flush=True)
    import getpass
    print("got", repr(input("Go on? ")), flush=True); print("secret", len(getpass.getpass("word: ")), flush=True); sys.exit(4)
if w == "waits":
    heard = []
    def h(s, _):
        heard.append(s); print("heard", s, flush=True)
    for s in (2, 15, 1): signal.signal(s, h)
    print("ready", os.getpid(), flush=True)
    end = time.time() + 20
    while time.time() < end and not heard: time.sleep(0.02)
    time.sleep(0.5); print("end", heard, flush=True); sys.exit(9)
"""
put(STAND)
print("first on the PATH:", shutil.which("lunafold", path=env["PATH"]))
# 1 the words
for words in (["a b", "\"", "'", "--", "--help", "-x", "--version", "", "$HOME `id` \\ *", "é\n日本", "-", "a" * 100_000]):
    pass
W1 = ["a b", "\"", "'", "--", "--help", "-x", "--version", "", "$HOME `id` \\ *", "é\n日本", "-", "a" * 100_000]
c, o, e = run([SETUP, "words", "7", *W1])
say("words as they were typed, exit 7", c == 7 and json.loads(o) == ["words", "7", *W1] and not e, (c, e[:200]))
for n in (0, 1, 2, 130, 255):
    c, _, _ = run([SETUP, "words", str(n)]); say(f"exit {n}", c == n, c)
for s in (9, 15, 11, 13, 6):
    c, _, _ = run([SETUP, "dies", str(s)]); say(f"ended by signal {s}: {128 + s}", c == 128 + s, c)
# 2 what it reads and writes
big = os.urandom(6_000_000)
want = f"{len(big)} {hashlib.sha256(big).hexdigest()}"
c, o, e = run([SETUP, "reads"], input=big); say("6 MB through a pipe into it", o.decode().strip() == want, o[:80])
open(W + "/big", "wb").write(big)
c, o, e = run([SETUP, "reads"], stdin=open(W + "/big", "rb")); say("6 MB from a file into it", o.decode().strip() == want, o[:80])
c, o, e = run([SETUP, "writes"]); say("5 MB out of it", len(o) == 5_000_000, len(o))
r = subprocess.run(["bash", "-c", "set -o pipefail; lunafold writes | head -c 10 | wc -c; echo ${PIPESTATUS[0]}"], env=env, capture_output=True, text=True, timeout=60)
say("a reader that goes away ends it", r.stdout.split()[:1] == ["10"], (r.stdout, r.stderr[-200:]))
r = subprocess.run(["bash", "-c", "lunafold words 3 <&- ; echo $?"], env=env, capture_output=True, text=True, timeout=60)
say("no standard input at all", r.stdout.strip().endswith("3"), (r.stdout, r.stderr[-300:]))
# 3 signals
def waits(send, many=False):
    p = subprocess.Popen([SETUP, "waits"], env=env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, text=True, start_new_session=True)
    pid = int(p.stdout.readline().split()[1]); send(p.pid); t = time.time(); alive = True
    try: o, _ = p.communicate(timeout=6)
    except subprocess.TimeoutExpired: o = "NOT HEARD in 6 s"; os.killpg(p.pid, 9); p.communicate()
    time.sleep(0.3)
    try: os.kill(pid, 0)
    except OSError: alive = False
    if alive:
        os.kill(pid, 9)
    return p.returncode, o.replace("\n", "; "), f"{time.time() - t:.1f} s", "program still there" if alive else ""
r = waits(lambda p: os.killpg(p, 2)); say("Ctrl-C for the group", r[0] == 9 and "end [2]" in r[1], r)
r = waits(lambda p: os.kill(p, 15)); say("SIGTERM for setup alone", r[0] == 9 and "end [15]" in r[1], r)
r = waits(lambda p: os.killpg(p, 15)); say("SIGTERM for the group", r[0] == 9, r)
r = waits(lambda p: os.kill(p, 2)); say("SIGINT for setup alone is handed on", r[0] == 9, r)
r = waits(lambda p: os.kill(p, 1)); say("SIGHUP for setup alone is handed on", r[0] == 9, r)
r = subprocess.run(["timeout", "-s", "INT", "2", "lunafold", "waits"], env=env, capture_output=True, text=True, stdin=subprocess.DEVNULL, timeout=40); say("timeout -s INT", "heard 2" in r.stdout, (r.returncode, r.stdout))
# 4 a terminal
def terminal(args, steps, t=20):
    pid, fd = pty.fork()
    if pid == 0: os.chdir(W); os.execvpe(args[0], args, env)
    got, steps, end = b"", list(steps), time.time() + t
    while time.time() < end:
        r, _, _ = select.select([fd], [], [], 0.2)
        if r:
            try: d = os.read(fd, 65536)
            except OSError: break
            if not d: break
            got += d
        if steps and steps[0][0] in got: time.sleep(0.2); os.write(fd, steps.pop(0)[1])
    st = None
    for _ in range(50):
        q, s = os.waitpid(pid, os.WNOHANG)
        if q: st = os.waitstatus_to_exitcode(s); break
        time.sleep(0.1)
    if st is None: os.kill(pid, 9); os.waitpid(pid, 0)
    return st, got.decode(errors="replace").replace("\r\n", "; ")
st, got = terminal([SETUP, "asks"], [(b"Go on? ", b"yes please\n"), (b"word: ", b"topsecret\n")]); say("a question in a terminal, and a hidden word", st == 4 and "tty True True True" in got and "'yes please'" in got and "secret 9" in got and "topsecret" not in got, (st, got))
st, got = terminal([SETUP, "waits"], [(b"ready", b"\x03")]); say("Ctrl-C in a terminal, heard once", st == 9 and "end [2]" in got, (st, got))
r = terminal(["bash", "-c", "stty -a > before; lunafold asks; stty -a > after; cmp before after && echo SAME"], [(b"Go on? ", b"y\n"), (b"word: ", b"x\n")]); say("the terminal is as it was", "SAME" in r[1], r)
# 5 setup's own words, and no program
os.unlink(BIN + "/lunafold")
c, o, e = run([SETUP, "status"]); say("no program: one sentence, exit 2", c == 2 and b"Setup has no command status" in e, (c, o, e))
c, o, e = run([SETUP, "mcp"], input=b'{"jsonrpc":"2.0","id":1,"method":"ping"}\n'); say("no program, mcp: nothing on its output", c == 2 and o == b"", (c, o, e))
# 6 broken programs
for name, text, mode in (("not allowed to start", STAND, 0o644), ("no program format", "\x00\x01garbage", 0o755), ("empty", "", 0o755)):
    put(text, mode); c, o, e = run([SETUP, "status"]); say(f"broken ({name})", c != 0 and b"npx lunafold" in e and b"at " not in e, (c, o, e))
os.unlink(BIN + "/lunafold"); os.symlink("/nowhere/lunafold", BIN + "/lunafold"); c, o, e = run([SETUP, "status"]); say("broken (a link to nothing)", c == 2, (c, e))
os.unlink(BIN + "/lunafold"); os.mkdir(BIN + "/lunafold"); c, o, e = run([SETUP, "status"]); say("broken (a folder)", c == 2, (c, e)); os.rmdir(BIN + "/lunafold")
# 7 the real program behind it
shutil.copy2(REAL, BIN + "/lunafold")
def both(args, **kw):
    a, b = run([SETUP, *args], **kw), run([BIN + "/lunafold", *args], **kw)
    return a, b
for args in (["status"], ["machines", "--json"], ["run", "--help"], ["help", "run"], ["help", "--all"], ["help"], ["version"], ["version", "--json"], ["nonsense"], ["Status"], ["run", "box", "--", "sh", "-c", "a b"], ["jobs", "read", "a b"], ["join-check"], ["yes"]):
    a, b = both(args); say("as the program itself: lunafold " + " ".join(args), a == b, "" if a == b else (a[0], a[1][:160], a[2][:260], "PROGRAM", b[0], b[1][:100], b[2][:160]))
for args in ([], ["--version"], ["--help"], ["--json", "status"], ["add", "--help"], ["join", "--help"]):
    c, o, e = run([SETUP, *args]); print("note lunafold " + " ".join(args), c, o[:120], e[:200])
talk = b"".join(json.dumps(m).encode() + b"\n" for m in ({"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "t", "version": "1"}}}, {"jsonrpc": "2.0", "method": "notifications/initialized"}, {"jsonrpc": "2.0", "id": 2, "method": "tools/list"}))
a, b = both(["mcp"], input=talk)
say("lunafold mcp: the same answers, only JSON, and it ends with its input", a[0] == b[0] and a[1] == b[1] and a[1].count(b"\n") == 2 and all(json.loads(l) for l in a[1].splitlines()), (a[0], a[1][:120], a[2][:200], b[0], b[1][:80]))
# an agent: stays open, asks, then ends it
p = subprocess.Popen([SETUP, "mcp"], env=env, cwd=W, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)
p.stdin.write(talk); p.stdin.flush(); l = [p.stdout.readline(), p.stdout.readline()]; p.stdin.close(); t = time.time()
try: p.wait(10); say("an agent closes the input: both end", True, f"{time.time() - t:.1f} s, exit {p.returncode}")
except subprocess.TimeoutExpired: os.killpg(p.pid, 9); say("an agent closes the input: both end", False)
# 8 npx
for args in (["npx", "lunafold", "--version"], ["npx", "lunafold", "words-nobody-knows"], ["npx", "lunafold"], ["npx", "lunafold", "add", "--help"], ["npx", "lunafold", "machines"]):
    c, o, e = run(args, timeout=120); print("note", " ".join(args), c, o[:160], e[:200])
for who, p in (("the program", BIN + "/lunafold"), ("setup", SETUP)):
    c, o, e = run([p, "add", "--help"], timeout=120); print(f"note lunafold add --help by {who}:", c, o[:120], e[:300])
    c, o, e = run([p, "setup", "--help"], timeout=120); print(f"note lunafold setup --help by {who}:", c, o[:120], e[:300])
t = time.time(); [run([SETUP, "version"]) for _ in range(5)]; print(f"note one command through setup: {(time.time() - t) / 5 * 1000:.0f} ms"); t = time.time(); [run([BIN + "/lunafold", "version"]) for _ in range(5)]; print(f"note by itself: {(time.time() - t) / 5 * 1000:.0f} ms")
print("RED:", bad)
sys.exit(1 if bad else 0)

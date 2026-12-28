"""Stands for a training in the day of a PC that takes commands (jobs.test.ts). It lies in the project and runs on the PC.

    python train.py --name "a b" [--steps 1000] [--out checkpoints] [--mib 1]

It trains until its steps are done, until the file `finish-<name>` lies in the home folder, or until somebody interrupts it.
Every second it prints a step and saves in the ways that real trainings save: over the last file, as a new file that takes
the place of the last one (os.replace), and as a new folder that gets its name at the end (os.rename), of which it keeps
three. A small state.json goes beside them with os.replace. A save that fails is noted and the training goes on, so one run
counts all of them. What it notes lies in the home folder, where nothing syncs, a line of JSON each:

    starts.log   each start: which python, and what it found
    saves.log    each save, with the error of one that failed
    ends.log     each end, with its exit code
"""
import argparse
import hashlib
import json
import os
import shutil
import signal
import sys
import time

HOME = os.path.expanduser("~")


def note(log, **line):
    with open(os.path.join(HOME, log), "a", encoding="utf-8") as f:
        f.write(json.dumps({"at": int(time.time() * 1000), "name": args.name, **line}) + "\n")


def save(way, step, how):
    try:
        how()
    except OSError as e:
        note("saves.log", way=way, step=step, error=f"{type(e).__name__}: {e}")
    else:
        note("saves.log", way=way, step=step, error=None)


def write(path, data):
    with open(path, "wb") as f:
        f.write(data)


def checkpoint(step):
    at = lambda *p: os.path.join(args.out, *p)
    weights = os.urandom(args.mib * 1024 * 1024)
    state = json.dumps({"name": args.name, "step": step}).encode()

    def replace(name, data):
        write(at(name + ".tmp"), data)
        os.replace(at(name + ".tmp"), at(name))

    def folder():
        fresh = at(f"step-{step}.tmp")
        os.makedirs(fresh)
        write(os.path.join(fresh, "model.bin"), weights)
        write(os.path.join(fresh, "state.json"), state)
        for old in (step, step - 3):  # that of an earlier training, and the fourth one
            if os.path.isdir(at(f"step-{old}")):
                shutil.rmtree(at(f"step-{old}"))
        os.rename(fresh, at(f"step-{step}"))

    save("over", step, lambda: write(at("last.bin"), weights))
    save("replace", step, lambda: replace("best.bin", weights))
    save("folder", step, folder)
    save("small", step, lambda: replace("state.json", state))


def data():
    """What lies in data/, all of it read."""
    count, size, sums = 0, 0, hashlib.sha256()
    for name in sorted(os.listdir("data")) if os.path.isdir("data") else []:
        with open(os.path.join("data", name), "rb") as f:
            while piece := f.read(1 << 20):
                size += len(piece)
                sums.update(piece)
        count += 1
    return {"files": count, "bytes": size, "sha256": sums.hexdigest()}


def secret():
    """A value of .env, as a training reads its key."""
    if not os.path.exists(".env"):
        return None
    with open(".env", encoding="utf-8") as f:
        return dict(line.strip().split("=", 1) for line in f if "=" in line).get("TRAIN_KEY")


def interrupted(*_):
    # The other systems ask with SIGTERM, the program and its process group.
    signal.signal(signal.SIGTERM, signal.SIG_IGN)
    raise KeyboardInterrupt


def train():
    own = os.path.isdir(".venv") and os.path.samefile(sys.prefix, ".venv")
    found = data()
    key = secret()
    note("starts.log", pid=os.getpid(), python=sys.executable, own=own, data=found, key=hashlib.sha256(key.encode()).hexdigest() if key else None)
    print(f"python is {'the one of .venv' if own else sys.executable}", flush=True)
    print(f"data/ has {found['files']} files, {found['bytes']} bytes", flush=True)
    os.makedirs(args.out, exist_ok=True)
    finish = os.path.join(HOME, f"finish-{args.name}")
    step = 0
    try:
        while step < args.steps and not os.path.exists(finish):
            time.sleep(1)
            step += 1
            checkpoint(step)
            print(f"{step} of {args.steps} \u2192 loss {1 / step:.3f}", flush=True)
    except KeyboardInterrupt:
        print("interrupted: saving once more", flush=True)
        checkpoint(step + 1)
        with open(os.path.join(args.out, "interrupted.txt"), "w", encoding="utf-8") as f:
            f.write(f"saved at step {step}\n")
        return 130
    print("the training is over", flush=True)
    return 0


parser = argparse.ArgumentParser()
parser.add_argument("--name", required=True)
parser.add_argument("--steps", type=int, default=1000)
parser.add_argument("--out", default="checkpoints")
parser.add_argument("--mib", type=int, default=1)
args = parser.parse_args()
if os.name != "nt":
    signal.signal(signal.SIGTERM, interrupted)
code = 1
try:
    code = train()
finally:
    note("ends.log", code=code)
sys.exit(code)

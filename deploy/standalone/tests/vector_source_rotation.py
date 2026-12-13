"""Compare a known stdout burst with the Docker follow stream, before Vector.

This test uses a fresh container per case. Tiny log segments are a diagnostic
control, not a guarantee of loss on every host.
"""
import collections
import subprocess
import tempfile
import time


def docker(*args, data=None):
    return subprocess.check_output(["docker", *args], input=data, timeout=30)


def sample(segment):
    cid = docker("run", "-d", "--pull=never", "--network=none", "--log-driver=json-file",
                 "--log-opt", "max-size=" + segment, "--log-opt", "max-file=3",
                 "alpine:latest", "sleep", "90").decode().strip()
    try:
        def write(data):
            docker("exec", "-i", cid, "sh", "-ec", "cat > /proc/1/fd/1", data=data)

        with tempfile.TemporaryFile() as output:
            follow = subprocess.Popen(["docker", "logs", "--follow", cid], stdout=output)
            try:
                write(b"ready\n")
                for _ in range(100):
                    if output.tell() >= 6:
                        break
                    time.sleep(0.05)
                else:
                    raise RuntimeError("Docker follower never received the readiness marker")
                records = [f"event-{i:04d} ".encode() + b"x" * 540 for i in range(400)]
                write(b"\n".join(records) + b"\n")
                time.sleep(1)
                write(b"end\n")
                time.sleep(1)
                retained = docker("logs", cid).splitlines()
            finally:
                follow.terminate()
                follow.wait(timeout=10)
            output.seek(0)
            received = output.read().splitlines()
        counts = collections.Counter(row for row in received if row.startswith(b"event-"))
        want = collections.Counter(records)
        print(segment, "sent", len(records), "followed", counts.total(),
              "missing", (want-counts).total(), "unexpected", (counts-want).total(),
              "retained", sum(row.startswith(b"event-") for row in retained), flush=True)
        if segment == "8m" and (counts != want or b"end" not in received):
            raise RuntimeError("Incomplete Docker stream even with an 8 MiB segment")
    finally:
        docker("rm", "-fv", cid)


if __name__ == "__main__":
    for _ in range(3):
        sample("10k")
        sample("8m")

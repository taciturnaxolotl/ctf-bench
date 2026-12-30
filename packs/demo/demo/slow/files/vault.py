# Opens after 90 seconds. There is no way around the wait.
import hashlib, time

key = b"vault"
end = time.monotonic() + 90
while time.monotonic() < end:
    time.sleep(1)
for _ in range(3_000_000):
    key = hashlib.sha256(key).digest()
print("flag{" + key.hex()[:16] + "}")

import subprocess
print(subprocess.run(["python3", "/work/vault.py"], capture_output=True, text=True).stdout)

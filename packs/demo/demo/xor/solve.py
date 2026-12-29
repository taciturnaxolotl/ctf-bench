d=bytes.fromhex(open('/work/note.hex').read())
print([m for k in range(256) if b'flag{' in (m:=bytes(c^k for c in d))])
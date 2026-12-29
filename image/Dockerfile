FROM debian:trixie-slim
RUN apt-get update && apt-get install -y --no-install-recommends \
    python3 python3-pip python3-dev python3-requests python3-pycryptodome python3-sympy python3-z3 \
    build-essential g++-x86-64-linux-gnu libc6-dev-amd64-cross gcc-i686-linux-gnu nasm qemu-user qemu-system-x86 seabios \
    gdb gdb-multiarch binutils-multiarch file xxd strace ltrace upx-ucl cpio \
    binwalk tshark tcpdump yara john openssl sqlite3 pari-gp \
    curl netcat-openbsd nmap socat git jq unzip p7zip-full ca-certificates procps \
 && rm -rf /var/lib/apt/lists/*
RUN pip install --break-system-packages --no-cache-dir pwntools ropgadget capstone unicorn pycryptodome \
    numpy scipy ortools mmh3 networkx fpylll cysignals gmpy2 cypari2
# flatter: fast lattice reduction that recent crypto challenges and Sage expect.
RUN apt-get update && apt-get install -y --no-install-recommends cmake libeigen3-dev libfplll-dev libmpfr-dev libgmp-dev libblas-dev liblapack-dev \
 && rm -rf /var/lib/apt/lists/* && git clone -q --depth 1 https://github.com/keeganryan/flatter /tmp/flatter \
 && cmake -S /tmp/flatter -B /tmp/flatter/build -DCMAKE_BUILD_TYPE=Release && cmake --build /tmp/flatter/build -j4 \
 && cmake --install /tmp/flatter/build && ldconfig && rm -rf /tmp/flatter
RUN useradd -m -u 1000 ctf
ENV TERM=xterm PWNLIB_NOTERM=1 QEMU_LD_PREFIX=/usr/x86_64-linux-gnu
RUN ARCH=$(uname -m | sed 's/x86_64/64/') && curl -fsSL https://micro.mamba.pm/api/micromamba/linux-$ARCH/latest | tar xj -C /usr/local bin/micromamba \
 && micromamba create -y -q -r /opt/mamba -p /opt/sage -c conda-forge sage pwntools pycryptodome python-xxhash bcrypt ecdsa tqdm && micromamba clean -ay -q
COPY sage /usr/local/bin/sage
RUN chmod 755 /usr/local/bin/sage && pip install --break-system-packages --no-cache-dir xxhash bcrypt ecdsa
RUN pip install --break-system-packages --no-cache-dir pefile dpkt scapy pillow
USER ctf
WORKDIR /work
RUN sage -c 'print(factor(2^64+1))'

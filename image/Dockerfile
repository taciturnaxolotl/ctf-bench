# Everything here is pinned, so two installs give models the same tools.
# Debian packages come from a dated snapshot, the rest from image/lock.
FROM debian:trixie-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979
ARG SNAPSHOT=20261227T000000Z
RUN rm -f /etc/apt/sources.list.d/* && printf '%s\n' \
    "deb http://snapshot.debian.org/archive/debian/$SNAPSHOT trixie main" \
    "deb http://snapshot.debian.org/archive/debian/$SNAPSHOT trixie-updates main" \
    "deb http://snapshot.debian.org/archive/debian-security/$SNAPSHOT trixie-security main" > /etc/apt/sources.list \
 && printf 'Acquire::Check-Valid-Until "false";\nAcquire::Retries "8";\n' > /etc/apt/apt.conf.d/99snapshot
RUN apt-get update && apt-get install -y --no-install-recommends \
    python3 python3-pip python3-dev python3-requests python3-pycryptodome python3-sympy python3-z3 \
    build-essential g++-x86-64-linux-gnu libc6-dev-amd64-cross gcc-i686-linux-gnu nasm qemu-user qemu-system-x86 seabios \
    gdb gdb-multiarch binutils-multiarch file xxd strace ltrace upx-ucl cpio \
    binwalk tshark tcpdump yara john openssl sqlite3 pari-gp \
    curl netcat-openbsd nmap socat git jq unzip p7zip-full ca-certificates procps \
 && rm -rf /var/lib/apt/lists/*
COPY lock /opt/lock
RUN pip install --break-system-packages --no-cache-dir -r /opt/lock/python.txt
# flatter: fast lattice reduction that recent crypto challenges and Sage expect.
RUN apt-get update && apt-get install -y --no-install-recommends cmake libeigen3-dev libfplll-dev libmpfr-dev libgmp-dev libblas-dev liblapack-dev \
 && rm -rf /var/lib/apt/lists/* && git clone -q https://github.com/keeganryan/flatter /tmp/flatter \
 && git -C /tmp/flatter checkout -q d2b8026f29b4a69e987b15d4b240f8a5053275d3 && git -C /tmp/flatter submodule update -q --init --recursive \
 && cmake -S /tmp/flatter -B /tmp/flatter/build -DCMAKE_BUILD_TYPE=Release && cmake --build /tmp/flatter/build -j4 \
 && cmake --install /tmp/flatter/build && ldconfig && rm -rf /tmp/flatter
RUN useradd -m -u 1000 ctf
ENV TERM=xterm PWNLIB_NOTERM=1 QEMU_LD_PREFIX=/usr/x86_64-linux-gnu
RUN ARCH=$(uname -m | sed 's/x86_64/64/') && curl -fsSL https://micro.mamba.pm/api/micromamba/linux-$ARCH/2.10.0 | tar xj -C /usr/local bin/micromamba \
 && micromamba create -y -q -r /opt/mamba -p /opt/sage -f /opt/lock/sage-$(uname -m).txt && micromamba clean -ay -q
COPY sage /usr/local/bin/sage
RUN chmod 755 /usr/local/bin/sage
USER ctf
WORKDIR /work
RUN sage -c 'print(factor(2^64+1))'

# The default image plus the servers that web challenges run on. A challenge
# asks for it with image = "ctfbench:web".
FROM ctfbench:latest
USER root
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
    nginx-light nodejs openjdk-21-jdk-headless mariadb-server python3-flask python3-pymysql \
 && rm -rf /var/lib/apt/lists/* /var/lib/mysql/* && mkdir -p /var/lib/mysql && chown mysql:mysql /var/lib/mysql
USER ctf

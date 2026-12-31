FROM mcr.microsoft.com/devcontainers/python:3.13-bookworm

RUN apt-get update && export DEBIAN_FRONTEND=noninteractive \
     && apt-get -y install libgmp-dev libmpfr-dev libmpc-dev postgresql-15 redis-server \
     && rm -rf /var/lib/apt/lists/*

# Tests start private PostgreSQL and Redis instances on temporary ports.
ENV PATH="/usr/lib/postgresql/15/bin:${PATH}"

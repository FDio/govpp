ARG VPP_VERSION=v26.06
ARG UBUNTU_VERSION=24.04

FROM ubuntu:${UBUNTU_VERSION}@sha256:168a88cc61bdd95c8f871e3903d4e0a525e340c2b28a70dadd6d1503ecc7c391 AS vppbuild

RUN set -eux;\
    apt-get update && env DEBIAN_FRONTEND=noninteractive TZ=US/Central apt-get install -y \
    asciidoc \
    ca-certificates \
    git \
    iproute2 \
    iputils-ping \
    make \
    python3 \
    sudo \
    tcpdump \
    && rm -rf /var/lib/apt/lists/*

RUN git clone https://github.com/FDio/vpp.git

WORKDIR /vpp

ARG VPP_VERSION
RUN git checkout ${VPP_VERSION}

RUN set -eux; \
    env DEBIAN_FRONTEND=noninteractive TZ=US/Central UNATTENDED=y make install-dep
RUN set -eux; \
    make pkg-deb \
    ./src/scripts/version > /vpp/VPP_VERSION

FROM vppbuild AS vppinstall

RUN set -eux; \
    env VPP_INSTALL_SKIP_SYSCTL=false apt install -f -y --no-install-recommends /vpp/build-root/*.deb ; \
    rm -rf /var/lib/apt/lists/*; \
    rm -rf /pkg

FROM golang:1.27.5-alpine3.25@sha256:373193bcdbf03ded14f4fce730caddd5fd877bebf719d7829c50a75589e45c8d AS binapi-generator

ENV GO111MODULE=on
ENV CGO_ENABLED=0
ENV GOBIN=/bin

ARG GOVPP_VERSION

COPY . /govpp

WORKDIR /govpp

RUN go build -o /bin/binapi-generator ./cmd/binapi-generator

FROM binapi-generator AS gen

COPY --from=vppinstall /usr/share/vpp/api/ /usr/share/vpp/api/
COPY --from=vppinstall /vpp/VPP_VERSION /VPP_VERSION

WORKDIR /gen/binapi

CMD ["sh", "-c", "VPP_VERSION=$(cat /VPP_VERSION) go generate ."]

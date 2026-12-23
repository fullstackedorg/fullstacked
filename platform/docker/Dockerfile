# A box with the FullStacked CLI and nothing else: no git, no npm, no Node.js on the PATH. What
# agents need comes from the CLI; the harnesses are installed inside, by the user (docs/docker.md).
#
#   node platform/node/build-cli.ts --target linux-arm64    the CLI's archive, in dist/cli
#   docker build -f platform/docker/Dockerfile --build-arg VERSION=<V> -t fullstacked dist/cli

FROM debian:trixie-slim AS cli
ARG VERSION
ARG TARGETARCH
COPY fullstacked-cli-${VERSION}-linux-*.tar.gz /tmp/
RUN case "$TARGETARCH" in amd64) arch=x64 ;; *) arch=$TARGETARCH ;; esac \
    && mkdir /fullstacked \
    && tar -xzf "/tmp/fullstacked-cli-$VERSION-linux-$arch.tar.gz" -C /fullstacked --strip-components=1

FROM debian:trixie-slim
# libatomic1: the CLI's Node.js. ca-certificates and curl: the harnesses' installers. tini: ends what agents leave behind.
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl libatomic1 tini \
    && rm -rf /var/lib/apt/lists/*
COPY --from=cli /fullstacked /opt/fullstacked

# not root: harnesses refuse to run with full permission as root
RUN useradd --create-home --shell /bin/bash agent \
    && mkdir /projects \
    && chown agent:agent /projects
USER agent
ENV PATH=/opt/fullstacked/bin:/home/agent/.local/bin:/home/agent/.opencode/bin:/usr/local/bin:/usr/bin:/bin
WORKDIR /projects
# home: the harnesses, their sign-ins, the agent's settings and conversations
VOLUME ["/home/agent", "/projects"]
EXPOSE 9000

ENTRYPOINT ["tini", "--"]
CMD ["fullstacked", "agent", "serve", "/projects", "--host", "0.0.0.0"]

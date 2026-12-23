# 由 scripts/goal009/build.sh 放入固定 Go 工具链及 vendor，构建时无需访问网络。
FROM scratch AS build
COPY sdk /go
COPY src /src
WORKDIR /src
ENV GOROOT=/go GOCACHE=/cache TMPDIR=/tmp CGO_ENABLED=0 GOTOOLCHAIN=local
COPY tmp /tmp
RUN ["/go/bin/go","build","-p","4","-mod=vendor","-trimpath","-ldflags=-s -w","-o","/operator","./cmd/operator"]
FROM scratch
COPY --from=build /operator /operator
USER 65532:65532
STOPSIGNAL SIGTERM
ENTRYPOINT ["/operator"]

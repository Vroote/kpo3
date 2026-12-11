FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN mkdir -p /out /image-data \
    && CGO_ENABLED=0 go build -trimpath -o /out/ ./cmd/...

FROM scratch AS store
COPY --from=build /out/store /server
COPY --from=build --chown=65532:65532 /image-data/ /data/
USER 65532:65532
ENTRYPOINT ["/server"]

FROM scratch AS analyze
COPY --from=build /out/analyze /server
COPY --from=build --chown=65532:65532 /image-data/ /data/
USER 65532:65532
ENTRYPOINT ["/server"]

FROM scratch AS gateway
COPY --from=build /out/gateway /server
USER 65532:65532
ENTRYPOINT ["/server"]

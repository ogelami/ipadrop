FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /ipadrop . && mkdir /data

FROM gcr.io/distroless/static:nonroot
COPY --from=build /ipadrop /ipadrop
COPY --from=build --chown=65532:65532 /data /data
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/ipadrop"]

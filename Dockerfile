# Builds a small image that holds only the scoreboard binary.
#
#   docker build -t scoreboard .
#   docker run -p 8080:8080 -v scoreboard-data:/data scoreboard
#
# Behind a reverse proxy that terminates TLS this works as it is. Without a
# proxy, add -e LVT_TRUST_FORWARDED_HEADERS=false.

FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/scoreboard . \
	&& mkdir /out/data

# For hosts that mount the data volume owned by root, such as Fly.io, where
# the container is the only thing in its own small virtual machine:
#   docker build --target rootful -t scoreboard .
FROM gcr.io/distroless/static-debian12 AS rootful
COPY --from=build /out/scoreboard /scoreboard
ENV DB_PATH=/data/scoreboard.db PORT=8080
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s CMD ["/scoreboard", "--healthcheck"]
ENTRYPOINT ["/scoreboard"]

# The default image runs as a user without privileges.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/scoreboard /scoreboard
# The database lives in /data, owned by the user the server runs as.
COPY --from=build --chown=nonroot:nonroot /out/data /data
ENV DB_PATH=/data/scoreboard.db PORT=8080
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s CMD ["/scoreboard", "--healthcheck"]
ENTRYPOINT ["/scoreboard"]

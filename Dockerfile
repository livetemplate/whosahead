# Builds a small image that holds only the scoreboard binary.
#
#   docker build -t scoreboard .
#   docker run -p 8080:8080 -v scoreboard-data:/data scoreboard
#
# Behind a reverse proxy that terminates TLS this works as it is. Without a
# proxy, add -e LVT_TRUST_FORWARDED_HEADERS=false.
#
# The server does not serve PocketBase's dashboard. To look at the data,
# run the binary on a copy of the volume with "serve --dev" on a machine
# that only you can reach.

FROM golang:1.27 AS build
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
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s CMD ["/scoreboard", "healthcheck"]
ENTRYPOINT ["/scoreboard"]
CMD ["serve", "--http=0.0.0.0:8080", "--dir=/data"]

# The default image runs as a user without privileges.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/scoreboard /scoreboard
# PocketBase keeps its data in /data, owned by the user the server runs as.
COPY --from=build --chown=nonroot:nonroot /out/data /data
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s CMD ["/scoreboard", "healthcheck"]
ENTRYPOINT ["/scoreboard"]
CMD ["serve", "--http=0.0.0.0:8080", "--dir=/data"]

# Railway start: checks the variables, creates the owner from ADMIN_EMAIL and
# ADMIN_PASSWORD on a fresh database, and shows a notice page instead of a
# crash loop. Source in wrapper/.
# upgrade: skip
FROM golang:1.27.5-alpine AS start
WORKDIR /src
COPY wrapper/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /railway-start .

FROM ghcr.io/coollabsio/owlee:0.1.0
COPY --from=start /railway-start /railway-start
ENTRYPOINT ["/railway-start"]
CMD []

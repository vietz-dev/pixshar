FROM node:26-bookworm-slim AS frontend
WORKDIR /src/frontend
COPY pixshar-go/frontend/package.json pixshar-go/frontend/package-lock.json ./
RUN npm ci
COPY pixshar-go/frontend/ ./
RUN npm run build -- --outDir /out/build --emptyOutDir

FROM golang:1.27.4-bookworm AS build
WORKDIR /src
COPY pixshar-go/go.mod pixshar-go/go.sum ./
RUN go mod download
COPY pixshar-go/ ./
COPY --from=frontend /out/build/ ./resources/public/build/
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/pixshar .

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl imagemagick \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/pixshar /usr/local/bin/pixshar
ENV SERVER_HOST=0.0.0.0 SERVER_PORT=8080 PIXSHAR_MAGICK=convert
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/pixshar"]
CMD ["serve"]

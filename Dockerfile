FROM golang:1.27.4 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -o /out/hue-smart-outlet-mcp .

FROM scratch
COPY --from=build /out/hue-smart-outlet-mcp /hue-smart-outlet-mcp
USER 65532:65532
ENTRYPOINT ["/hue-smart-outlet-mcp"]

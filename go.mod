module nc

go 1.25.0

require (
	github.com/Tnze/go-mc v1.20.2
	github.com/andybalholm/brotli v1.3.0
	github.com/df-mc/goleveldb v1.1.9
	github.com/go-gl/mathgl v1.1.0
	github.com/google/uuid v1.6.0
	github.com/sandertv/go-raknet v1.15.2-0.20260705184311-0d1fd09e2cf6
	github.com/sandertv/gophertunnel v1.53.0
)

require (
	github.com/coreos/go-oidc/v3 v3.17.0 // indirect
	github.com/df-mc/go-playfab v1.0.0 // indirect
	github.com/df-mc/go-xsapi v1.0.1 // indirect
	github.com/df-mc/jsonc v1.0.5 // indirect
	github.com/go-jose/go-jose/v4 v4.1.4 // indirect
	github.com/golang/snappy v0.0.1 // indirect
	github.com/klauspost/compress v1.18.1 // indirect
	golang.org/x/image v0.21.0 // indirect
	golang.org/x/net v0.50.0 // indirect
	golang.org/x/oauth2 v0.36.0 // indirect
	golang.org/x/text v0.34.0 // indirect
)

replace github.com/sandertv/go-raknet => ./third_party/go-raknet

replace github.com/sandertv/gophertunnel => ./third_party/gophertunnel

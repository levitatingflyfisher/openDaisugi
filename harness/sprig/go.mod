module github.com/opendaisugi/sprig

go 1.25.12

require daisugi-verify v0.0.0

// sprig links daisugi's pando package (the conversation memory) in
// process. It imports no cgo and no module outside the standard library.
replace daisugi-verify => ../../clients/go

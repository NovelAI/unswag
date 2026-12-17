// Package goswaggerparity holds a differential test comparing a client from
// unswag client -goswagger-compat with one from go-swagger v0.33.1 on
// go-openapi/runtime v0.28: request bytes and response handling, operation
// by operation, for the Swagger 2.0 corpus in testdata/compat.json. It is a
// separate module so that unswag itself does not depend on go-swagger.
package goswaggerparity

// The generated go-swagger client imports these; requiring them here keeps
// them, at the versions go.mod pins, in the module the test builds it in.
import (
	_ "github.com/go-openapi/errors"
	_ "github.com/go-openapi/runtime/client"
	_ "github.com/go-openapi/strfmt"
	_ "github.com/go-openapi/swag"
	_ "github.com/go-openapi/validate"
)

module example.com/svc

go 1.27

require (
	github.com/gofrs/uuid/v5 v5.3.0
	corp/lib v0.0.0
	example.com/dep v1.2.3
	example.com/forked v1.0.0
	example.com/repl v0.0.0
	example.com/shared v0.0.0
)

replace (
	corp/lib => ../corplib
	example.com/forked => ../forked
)

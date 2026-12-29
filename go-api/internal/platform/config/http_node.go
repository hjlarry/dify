package config

type HTTPNode struct {
	Connect, Read, Write, Retries int
	Verify                        bool
}

func HTTPRequestNode() HTTPNode {
	return HTTPNode{Connect: envIntOr("HTTP_REQUEST_MAX_CONNECT_TIMEOUT", 10), Read: envIntOr("HTTP_REQUEST_MAX_READ_TIMEOUT", 600),
		Write: envIntOr("HTTP_REQUEST_MAX_WRITE_TIMEOUT", 600), Retries: envIntOr("SSRF_DEFAULT_MAX_RETRIES", 3), Verify: envBool("HTTP_REQUEST_NODE_SSL_VERIFY", true)}
}

#!/bin/sh
# OpenCloud's content security policy with Collabora's address allowed in frames
cat <<EOF
directives:
  child-src: ["'self'"]
  connect-src: ["'self'", "blob:"]
  default-src: ["'none'"]
  font-src: ["'self'"]
  frame-ancestors: ["'self'"]
  frame-src: ["'self'", "blob:", "$1/"]
  img-src: ["'self'", "data:", "blob:", "$1/"]
  manifest-src: ["'self'"]
  media-src: ["'self'"]
  object-src: ["'self'", "blob:"]
  script-src: ["'self'", "'unsafe-inline'"]
  style-src: ["'self'", "'unsafe-inline'"]
EOF

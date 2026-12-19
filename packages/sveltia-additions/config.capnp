# workerd's config for Sveltia CMS Additions: what upstream's templates/cloudflare/wrangler.jsonc says, in workerd's
# own format. main.go writes this beside worker.js and starts `workerd serve` on it.
using Workerd = import "/workerd/workerd.capnp";

const config :Workerd.Config = (
  services = [
    (name = "additions", worker = .additions),
    # --directory-path data=... says where; main.go points it at ~/data/sveltia-additions
    (name = "data", disk = (writable = true)),
  ],
  sockets = [
    # --socket-addr http=... says where. Caddy ends TLS, so the scheme the worker sees (and builds its own URLs
    # from) comes from X-Forwarded-Proto.
    (name = "http", service = "additions", http = (forwardedProtoHeader = "X-Forwarded-Proto")),
  ],
);

const additions :Workerd.Worker = (
  modules = [(name = "worker.js", esModule = embed "worker.js")],
  compatibilityDate = "2026-10-01",
  bindings = [
    (name = "ADMIN_SECRET", fromEnvironment = "ADMIN_SECRET"),
    (name = "DURABLE_OBJECT", durableObjectNamespace = "AdditionsDurableObject"),
  ],
  durableObjectNamespaces = [
    # uniqueKey names the folder the databases are in and is part of every object's id: never change it
    (className = "AdditionsDurableObject", uniqueKey = "sveltia-cms-additions", enableSql = true),
  ],
  durableObjectStorage = (localDisk = "data"),
);

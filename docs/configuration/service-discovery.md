# Service discovery

With `SERVICE_DISCOVERY_SECRET` and `AMQP_URL` set, the API announces itself on the RabbitMQ topic exchange `tmd.services`, like the other TMD services. Without `UNITS_URL` and `UNITS_TOKEN`, it also finds the units server there: the units server announces its URL, and the API asks it for an API token for this instance (the request and the encrypted reply are signed with the secret). The token acts as the units server's account `service:api`, is renewed at half its lifetime, and again after a 401 (e.g. when an administrator deleted the account). Until the units server is found, the units lists are empty and the units connection shows as disconnected. The protocol comes from tmd-kit's `servicebus` package, which pins its wire format.

The variables are `SERVICE_DISCOVERY_SECRET`, `SERVICE_URL`, `SERVICE_ANNOUNCE_INTERVAL`, `AMQP_URL` and `UNITS_ALLOW_HTTP` (see [Environment variables](environment.md)). Every TMD service must use the same `SERVICE_DISCOVERY_SECRET`.

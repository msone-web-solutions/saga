# PHP 8.5 mit Composer (saga-php:8.5) plus Node 26 für Laravel-Apps mit Vite.
# Node kommt aus dem offiziellen Image, nur die Laufzeit und npm werden übernommen.
FROM node:26-trixie-slim AS node

FROM saga-php:8.5
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -s ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
 && ln -s ../lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx \
 && node -v && npm -v
ENV npm_config_cache=/cache/npm npm_config_update_notifier=false npm_config_fund=false npm_config_audit=false

# NetBouncer edge — OpenResty with the netbouncer Lua module baked in.
# lua-resty-redis and lua-resty-core ship with the OpenResty bundle;
# lua-resty-ipmatcher is vendored in lua/ (Apache-2.0, see file header).
FROM openresty/openresty:alpine

COPY nginx.conf /usr/local/openresty/nginx/conf/nginx.conf
COPY lua/ /etc/nginx/lua/

EXPOSE 80

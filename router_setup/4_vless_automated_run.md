# Vless autonomous run
## Step 0: stop running XRay
Assume terminal 1 with setup ssh-connection to router is already up:
```
ps w | grep '[x]ray'
kill <Output PID>
```

## Step 1: transfer executable file:
(Terminal 2): prepare binary file:
```
mkdir -p /tmp/router-agent-transfer
cp dist/router_agent /tmp/router-agent-transfer/
chmod 755 /tmp/router-agent-transfer/router_agent
```
(Terminal 2): start HTTP-server on our computer Get Mac IP :
```
ipconfig getifaddr en0
```
(Terminal 2) And start HTTP-server with this IP:
```
cd dist
python3 -m http.server 8000 --bind <Your IP>
```
Get file on router:
```
wget -O /opt/bin/router_agent http://192.168.2.59:8000/router_agent
```
And make it executable:
```
chmod 755 /opt/bin/router_agent
```

## Step 2: add subcription URL to script
Add subscription link to router:
```
mkdir -p /opt/etc/xray
chmod 700 /opt/etc/xray
umask 077
```

Then paste the link to terminal after executing `read -r -s SUBSCRIPTION_URL` command and press `Enter`
```
printf '\n'
printf '%s\n' "$SUBSCRIPTION_URL" > /opt/etc/xray/subscription.url
unset SUBSCRIPTION_URL
chmod 600 /opt/etc/xray/subscription.url
```

## Step 3: setup certificates to router
(Terminal 2): move to project root and copy certificates:
```
cp /etc/ssl/cert.pem dist/ca-certificates.crt
ls -lh dist/ca-certificates.crt
```
(Terminal 2): once again start HTTP-server:
```
ipconfig getifaddr en0
cd dist
python3 -m http.server 8000 --bind <Your IP>
```
On router get script:
```
mkdir -p /opt/etc/ssl
wget -O /opt/etc/ssl/ca-certificates.crt \
  http://<Your IP>:8000/ca-certificates.crt
```
```
chmod 644 /opt/etc/ssl/ca-certificates.crt
```

## Step 4: run script
```
SSL_CERT_FILE=/opt/etc/ssl/ca-certificates.crt /opt/bin/router_agent
```

To verify:
```
curl --fail --silent \
  --max-time 30 \
  --proxy socks5h://192.168.2.1:1080 \
  https://api.ipify.org

echo
```
#!/bin/sh

# Regenerates the test certificates in this directory. The private keys are kept.
#
#   rootca.crt         the CA, self-signed with rootca.key
#   crt.pem            for helm.sh and 127.0.0.1, signed by the CA, key.pem
#   localhost-crt.pem  for localhost, signed by the CA, key.pem
#
# All three are valid for 100 years.

set -e
cd "$(dirname "$0")"

openssl req -new -x509 -config openssl.conf -extensions v3_ca -key rootca.key -days 36500 \
  -subj "/C=US/ST=CO/L=Boulder/O=Helm/CN=helm.sh" -out rootca.crt

# Working files of "openssl ca", see [CA_default] in openssl.conf.
mkdir ca
: > ca/index.txt

openssl req -new -config openssl.conf -key key.pem \
  -subj "/C=US/ST=CO/L=Boulder/O=Helm/CN=helm.sh" -out ca/key.csr
openssl ca -config openssl.conf -create_serial -batch -in ca/key.csr -out crt.pem

openssl req -new -config openssl.conf -reqexts v3_req_localhost -key key.pem \
  -subj "/C=CA/ST=ON/L=Kitchener/O=Helm/CN=localhost" -out ca/key.csr
openssl ca -config openssl.conf -create_serial -batch -in ca/key.csr -out localhost-crt.pem

rm -r ca

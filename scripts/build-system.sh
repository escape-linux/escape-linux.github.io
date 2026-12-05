#!/bin/bash
set -e

wget https://ftp.gnu.org/gnu/glibc/glibc-2.38.tar.gz
wget http://gondor.apana.org.au/~herbert/dash/files/dash-0.5.12.tar.gz
wget http://smarden.org/runit/runit-2.1.2.tar.gz

tar -xzf glibc-2.38.tar.gz
tar -xzf dash-0.5.12.tar.gz
tar -xzf runit-2.1.2.tar.gz

mkdir glibc-build && cd glibc-build
../glibc-2.38/configure --prefix=/usr
make -j$(nproc)
make install DESTDIR=$(pwd)/../sysroot
cd ..

cd dash-0.5.12
./configure --prefix=/usr
make -j$(nproc)
make install DESTDIR=$(pwd)/../sysroot
cd ..

cd admin/runit-2.1.2
package/compile
cp command/* ../../sysroot/bin/
cd ../../..

mkdir -p sysroot/bin
cp sys_packages/esc sysroot/bin/esc
chmod +x sysroot/bin/esc

mkdir -p output
cd sysroot
tar -czf ../output/escape-rootfs.tar.gz *

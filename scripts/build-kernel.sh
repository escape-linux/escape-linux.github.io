#!/bin/bash
set -e

wget https://cdn.kernel.org/pub/linux/kernel/v6.x/linux-6.18.tar.xz

tar -xf linux-6.18.tar.xz
cd linux-6.18

make defconfig

make -j$(nproc)

mkdir -p ../output
cp arch/x86/boot/bzImage ../output/vmlinuz-6.18-escape
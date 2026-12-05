#!/bin/bash
set -e

wget https://busybox.net/downloads/binaries/1.35.0-x86_64-linux-musl/busybox
chmod +x busybox

mkdir -p isodir/boot/grub
mkdir -p isodir/rootfs/bin
mkdir -p isodir/rootfs/dev
mkdir -p isodir/rootfs/proc
mkdir -p isodir/rootfs/sys
mkdir -p isodir/rootfs/tmp
mkdir -p isodir/rootfs/etc/esc

cp busybox isodir/rootfs/bin/
cp package_manager/esc isodir/rootfs/bin/
chmod +x isodir/rootfs/bin/esc

echo "https://raw.githubusercontent.com/escape-linux/escape-linux.github.io/main/repo" > isodir/rootfs/etc/esc/repos.conf

cat << 'EOF' > isodir/rootfs/init
#!/bin/busybox sh
/bin/busybox --install -s /bin
mount -t proc none /proc
mount -t sysfs none /sys
exec /bin/sh
EOF
chmod +x isodir/rootfs/init

cd isodir/rootfs
find . -print0 | cpio --null -ov --format=newc | gzip -9 > ../boot/initramfs.gz
cd ../../

cp kernel/vmlinuz-6.18-escape isodir/boot/

cat << 'EOF' > isodir/boot/grub/grub.cfg
set default="0"
set timeout=5

menuentry "Escape Linux" {
    linux /boot/vmlinuz-6.18-escape
    initrd /boot/initramfs.gz
}
EOF

grub-mkrescue -o escape-linux.iso isodir

mkdir -p output
mv escape-linux.iso output/

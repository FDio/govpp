.. _stats_fs_doc:

VPP stats segment FUSE filesystem
=================================

The stats_fs binary allows to create a FUSE filesystem to expose and to
browse the stats segment. It relies on the Go-FUSE library and requires
Go-VPP stats bindings to work.

The binary mounts a filesystem on the local machine with the data from
the stats segments. The counters can be opened and read as files
(e.g. in a Unix shell). Note that the value of a counter is determined
when the corresponding file is opened (as for /proc/interrupts).

Directories update their contents on epoch changes so that new counters
get added to the filesystem.

If a counter is also a directory prefix (for example, ``/foo`` and
``/foo/bar``), the directory keeps its name and the counter is exposed
as ``/foo.value``. If that filename is already occupied, a numeric
suffix is added, such as ``/foo.value.1``.

If replacing spaces with underscores makes two counter basenames identical,
the counter whose basename already matches the filename keeps that path.
The other counter uses the same ``.value`` suffix scheme.

The script ``install.sh`` is responsible for building and installing
the filesystem.

Usage
-----

The local Makefile contains targets for all the possible interactions
with the stats_fs binary.

Help
~~~~

A basic help menu

.. code:: bash

   make help

Install
~~~~~~~

Building the binary

.. code:: bash

   make install

Runtime test
~~~~~~~~~~~~

The runtime test starts an isolated VPP instance from ``VPP_DIR``,
generates traffic with a packet-generator interface, mounts the stats
filesystem, and verifies that ``/if/names`` and ``/if/rx`` match the
interface names and rx counters reported by ``show interface``. If the VPP
release image is missing, it is built with
``make -C $VPP_DIR build-release``. It requires FUSE and either root
privileges or ``user_allow_other`` enabled in ``/etc/fuse.conf``.

.. code:: bash

   sudo env VPP_DIR=/path/to/vpp make test-stats-fs

All artifacts (``stats_fs`` binary, VPP config, sockets, ``vpp.log``,
``vpp_stdout.log`` and ``vpp_stderr.log``) are written to
``/tmp/test-stats-fs.<timestamp>``. The directory is removed when the test
passes and preserved when it fails. Set ``DEBUG_STATS_FS=y`` (or ``yes``)
to preserve it after a passing run as well:

.. code:: bash

   sudo env VPP_DIR=/path/to/vpp DEBUG_STATS_FS=y make test-stats-fs

Start
~~~~~

Starts the filesystem. Requires a running VPP instance using the default
socket /run/vpp/stats.sock.

May require a privileged user (sudo)

.. code:: bash

   make start

Stop
~~~~

Stops and unmounts the filesystem if it is not busy.

May require a privileged user (sudo)

.. code:: bash

   make stop

Force unmount
~~~~~~~~~~~~~

Forces the unmount of the filesystem even if it is busy.

May require a privileged user (sudo)

.. code:: bash

   make force-unmount

Cleanup
~~~~~~~

Cleaning stats_fs binary.

May require a privileged user (sudo).

.. code:: bash

   make clean

Browsing the filesystem
-----------------------

The default mountpoint is /run/vpp/stats_fs_dir. You can browse the
filesystem as a regular user. Example:

.. code:: bash

   cd /run/vpp/stats_fs_dir
   cd sys/node
   ls -al
   cat names

Building and mounting the filesystem manually
---------------------------------------------

For more modularity, you can build and mount the filesystem manually.

Building
~~~~~~~~

Inside the local directory, you can build the go binary:

.. code:: bash

   go build

Mounting
~~~~~~~~

Then, you can mount the filesystem with the local binary.

May require a privileged user (sudo).

The basic usage is:

.. code:: bash

   ./stats_fs <MOUNT_POINT>

**Options:** - debug <true|false> (default is false) - socket
<statSocket> (default is /run/vpp/stats.sock) : VPP socket for stats

Unmounting the file system
~~~~~~~~~~~~~~~~~~~~~~~~~~

You can unmount the filesystem with the fusermount command.

May require a privileged user (sudo)

.. code:: bash

   fusermount -u /path/to/mountpoint

To force the unmount even if the resource is busy, add the -z option:

.. code:: bash

   fusermount -uz /path/to/mountpoint

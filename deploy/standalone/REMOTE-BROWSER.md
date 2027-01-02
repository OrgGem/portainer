# Remote browser với Firefox ESR

PoC dành cho **Portainer Administrator** trên Docker Standalone Linux. Mở **Containers → chọn container → Browser**. Chọn HTTP hoặc HTTPS, điền cổng **bên trong container**, đường dẫn khởi đầu rồi bấm **Start browser session**. Có thể nhập cổng chưa khai báo bằng `EXPOSE`. Ví dụ ứng dụng chỉ nghe trên `127.0.0.1:8080` dùng HTTP, cổng `8080` và đường dẫn `/`. Bấm vào khung hình để dùng chuột và bàn phím. Chọn **Expand** để dùng toàn bộ tab, **Restore** để trở lại bố cục cũ và **Disconnect** để đóng phiên.

## Chọn image

Quản trị viên pull image về Docker host trước, rồi chọn nó trong **Settings → Remote browser**. Danh sách chỉ gồm image chạy được phiên browser (nhận theo nhãn) đang có trên môi trường được chọn. Thay đổi áp dụng cho phiên mở sau đó, không cần khởi động lại Server. Khi ô này để trống, Server dùng biến `PORTAINER_BROWSER_IMAGE` nếu có. Cả hai đều trống thì tính năng tắt. Portainer không tự pull, nên hãy pull cùng image trên từng Docker host.

| Image | Cần build | Ghi chú |
|---|---|---|
| [`jlesage/firefox-esr`](https://hub.docker.com/r/jlesage/firefox-esr) | Không | Image công khai, dùng nguyên bản |
| Companion Agent, target `browser-agent` | Có | Một image cho cả Agent và browser, xem các mục bên dưới |

### Dùng `jlesage/firefox-esr`

Pull image trên **từng Docker host** muốn mở phiên (`docker pull`, hoặc **Images → Pull image**), rồi chọn nó trong **Settings → Remote browser**. Bản đã kiểm thử là `26.12.2`:

```text
jlesage/firefox-esr@sha256:32c4fd822e87a9289f89f5b69447cf970c8f3a7d1a86b8c0e9b317aea6148fde
```

- Server nhận ra image qua nhãn `org.label-schema.name` và `org.label-schema.vcs-url`, rồi truyền script khởi động vào worker. Không sửa hay build lại image. Giao diện web, cổng 5800/5900, đăng nhập và các biến `FF_*`, `WEB_*`, `VNC_*` của image **không được dùng**.
- Script phụ thuộc vào `Xvnc`, `nginx`, `openssl` và `timeout` có trong image. Hãy ghim digest. Khi đổi phiên bản, mở thử một phiên trước khi đưa vào dùng.
- Image này không có `socat`. `nginx` và `openssl s_client` trong image nối Docker Exec với Unix socket của VNC. TLS ở đoạn này chỉ vì `s_client` bắt buộc và nằm trọn trong worker.
- Khác với image Companion, worker này có `NET_BIND_SERVICE` trong *bounding set*, vì file `nginx` mang capability đó và kernel sẽ không chạy nó nếu thiếu. Tiến trình chạy bằng UID 10001 với `no-new-privileges` nên không tiến trình nào thực sự nhận quyền này. Các capability khác vẫn bị bỏ.
- `Xvnc` trong image gửi hình bằng H.264 nếu trình xem đề nghị, và noVNC hiển thị sai (nền xanh lục đậm). `Xvnc` không có tham số tắt, nên Server bỏ H.264 khỏi danh sách encoding của trình xem cho image này.
- Image khai báo `VOLUME /config`. Server gắn tmpfs vào đó nên Docker không tạo volume. Thêm tmpfs `/etc/firefox` cho chính sách Firefox, giống chính sách của image Companion.
- Với Docker qua Agent vẫn cần Companion Agent đã vá của repo này (image phát hành thông thường là đủ, không cần target `browser-agent`).

## Một image, hai chế độ chạy

1. Agent khởi động bằng entrypoint mặc định `./agent`. Không có Firefox hoặc X server chạy nền khi chưa mở phiên.
2. Portainer Server yêu cầu Docker Local hoặc Docker qua Agent tạo một container tạm bằng chính image đã cài, thay entrypoint thành `/app/browser`. Docker dùng `NetworkMode=container:<ID đầy đủ>` để Firefox truy cập loopback của ứng dụng. Container ứng dụng giữ nguyên filesystem, tiến trình và cấu hình cổng.
3. Trình xem noVNC được tải khi mở phiên. WebSocket cùng origin với Portainer truyền hình và thao tác qua Docker Exec hai chiều tới `/app/browser-bridge`. TigerVNC và X11 chỉ dùng Unix socket riêng của container tạm. Không cần publish cổng VNC, cài extension, thêm route HAProxy hoặc sửa CORS cho giao diện Portainer. Chính sách CORS, cookie, HTTPS và chuyển hướng **bên trong ứng dụng** vẫn do Firefox và ứng dụng xử lý.

## Bật thử image Companion trên host riêng

Build từ thư mục gốc của repo. Image Agent mặc định của quy trình phát hành vẫn giữ kích thước cũ. Chọn target sau để đóng gói Firefox.

```sh
docker build -f deploy/standalone/agent/Dockerfile --target browser-agent \
  -t portainer-agent:firefox-poc .
export PORTAINER_BROWSER_IMAGE=portainer-agent:firefox-poc   # hoặc chọn image này trong Settings
docker compose -f deploy/standalone/compose.yaml config --quiet
```

- Cài image đã build trên **từng Docker host** muốn mở phiên. Dùng cùng image cho service Agent, giữ nguyên socket, chứng thực, cấu hình mạng và các mount hiện có. Docker Local chỉ cần có image trên daemon. Nên dùng digest hoặc image ID tin cậy. Server tra image tại host, kiểm tra nhãn phiên bản và dùng image ID khi tạo container. Server không tự pull. Nhãn chỉ xác nhận tương thích, không xác thực nguồn image.
- Cập nhật cả Server và giao diện từ nhánh này. Chọn image trong **Settings → Remote browser**. Cách cũ vẫn dùng được: đặt `PORTAINER_BROWSER_IMAGE` trên **Server** và tạo lại service Server theo [hướng dẫn Compose](README.md). Để tắt, chọn **Not set** trong Settings và bỏ biến này. Tên image không xuất hiện trong API status công khai.
- Cần Docker hỗ trợ giới hạn CPU, RAM, PID và số liệu RAM host mới. Compose Local đã cấu hình sẵn. Với Agent, dùng [cấu hình Monitoring](METRICS.md) hiện có. Riêng phần kiểm tra RAM chỉ cần `PORTAINER_METRICS_HOST_ROOT=/host` và bind mount `/proc/meminfo:/host/proc/meminfo:ro` trên Agent. Không gắn bất kỳ mount host nào vào Firefox.
- Truy cập Portainer qua HTTPS. Reverse proxy phía trước Portainer phải giữ Host và chuyển tiếp WebSocket upgrade. Kiểm tra chứng chỉ của ứng dụng nếu dùng HTTPS qua `127.0.0.1`. PoC không tự bỏ xác minh chứng chỉ.

## Dán văn bản

Bấm vào ô cần điền trong trình duyệt từ xa, bấm **Paste text**, dán văn bản vào khung rồi bấm **Paste into browser**. Giao diện gửi văn bản (tối đa 10.000 ký tự) vào clipboard của phiên và nhấn Ctrl+V. Nếu ô chưa được chọn, bấm vào ô rồi tự nhấn Ctrl+V. Terminal chạy trên web thường dùng tổ hợp khác, như Ctrl+Shift+V.

- Chỉ một chiều: Xvnc chạy với `-SendCutText=0`, nên nội dung sao chép trong phiên không được gửi về máy bạn.
- Văn bản nằm trong clipboard của phiên cho đến khi phiên kết thúc. Trang trong phiên chỉ đọc được nó khi bạn dán vào trang, hoặc khi bạn đồng ý với lời nhắc dán của Firefox.
- Nếu dùng image Agent kèm browser, build lại image đó để có tính năng này. Image cũ bỏ qua văn bản gửi tới.

## Giới hạn vận hành

- Chỉ dùng với **ứng dụng tin cậy**. URL ban đầu giới hạn ở `127.0.0.1`, HTTP(S), cổng 1–65535 và đường dẫn đơn giản. Không truyền khóa, mật khẩu, query hoặc fragment. Firefox có thể theo liên kết, chuyển hướng và truy cập các địa chỉ khác mà mạng của container đích cho phép. Kiosk không phải cơ chế cô lập mạng.
- Không hỗ trợ Swarm, Edge, Docker TCP trực tiếp, Podman, ứng dụng dùng host network hoặc dùng chung namespace của container khác. Từ chối container đặc quyền, mount Docker socket và các dịch vụ hạ tầng được nhận diện. Chỉ dùng với tài khoản quản trị đã đăng nhập Portainer.
- Mỗi tài khoản có tối đa một phiên trên một Server. Mỗi Docker daemon có tối đa một container `portainer-browser-session`. Hình 1280×720, tối đa 15 FPS. Tắt lưu mật khẩu và extension. Clipboard chỉ đi một chiều, xem [Dán văn bản](#dán-văn-bản). Profile nằm trên tmpfs riêng. Không hỗ trợ âm thanh hoặc chia sẻ phiên.
- Container tạm chạy UID/GID 10001, rootfs chỉ đọc, bỏ capabilities (ngoại lệ trong bounding set của `jlesage/firefox-esr`, xem ở trên), bật no-new-privileges, không gắn Docker socket. Trần yêu cầu là 0,5 CPU, 768 MiB RAM, 512 PID. Docker có thể áp trần thấp hơn theo [chính sách tài nguyên](RUNTIME-LIMITS.md). Trang nặng có thể hết RAM và đóng phiên.
- Trước khi mở phải còn ít nhất 768 MiB cộng phần dự phòng lớn hơn giữa 512 MiB và 10% RAM host. Trong phiên, Server kiểm tra quyền, trạng thái ứng dụng và phần RAM dự phòng mỗi 10 giây. Thiếu số liệu hoặc xuống dưới mức dự phòng sẽ kết thúc phiên. Kiểm tra định kỳ không bảo đảm chống mọi đợt cạn RAM.
- Đóng trang, ngắt kết nối, đăng xuất, dừng hoặc khởi động lại ứng dụng sẽ kết thúc phiên khi Server phát hiện. Server giới hạn phiên 10 phút. Worker có thêm bộ đếm 10 phút tính từ lúc khởi động và tự thoát ngay cả khi mất kết nối Agent. Docker tự xóa worker sau khi thoát. Nếu Docker hoặc Server gặp sự cố giữa tạo và khởi động, kiểm tra trạng thái `created`, image ID và nhãn `io.portainer.browser.session` trước khi quản trị viên xóa thủ công theo ID.
- Audit ghi thao tác `container.browser` và định danh đích. Không ghi hình hay nội dung phím bấm. Repo này không bật tự động phiên nào khi chỉ mở trang chi tiết container.

## Kiểm tra với ứng dụng chỉ nghe loopback

Cần image `python:3.13-alpine` sẵn trên máy kiểm thử. Lệnh sau tạo ứng dụng và worker tạm, kiểm tra thao tác chuột, bàn phím, socket và thời hạn rồi dọn các container thử.

```sh
python3 -B deploy/standalone/agent/browser/runtime_smoke.py "$PORTAINER_BROWSER_IMAGE"
```

Để kiểm tra qua Server và Agent, chạy [fixture](tests/browser_session.py) bằng `python ... --serve` trong một container Python thử nghiệm có `--network=none`. Mở cổng 8080 từ màn hình Browser, click vào trang rồi gõ `poc21`. Trang sẽ hiện **Pointer and keyboard OK**. Sau khi ngắt kết nối, kiểm tra worker đã biến mất và Agent vẫn online. Thử lại với Docker Local.

Bài thử runtime độc lập có thể chạy trên Docker thiếu cgroup để xác minh đường truyền. Server mặc định từ chối mở phiên trên những host đó. Cần kiểm tra lại giới hạn tài nguyên, sandbox của Firefox và ứng dụng thực tế trên host đích trước khi dùng ngoài môi trường thử nghiệm.

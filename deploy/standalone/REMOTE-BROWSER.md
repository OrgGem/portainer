# Remote browser với Firefox ESR

PoC dành cho **Portainer Administrator** trên Docker Standalone Linux. Mở **Containers → chọn container → Browser**. Chọn HTTP hoặc HTTPS, điền cổng **bên trong container**, đường dẫn khởi đầu rồi bấm **Start browser session**. Có thể nhập cổng chưa khai báo bằng `EXPOSE`. Ví dụ ứng dụng chỉ nghe trên `127.0.0.1:8080` dùng HTTP, cổng `8080` và đường dẫn `/`. Bấm vào khung hình để dùng chuột và bàn phím. Chọn **Expand** để dùng toàn bộ tab, **Restore** để trở lại bố cục cũ và **Disconnect** để đóng phiên.

## Cài đặt trên Docker Local và Agent

Firefox chạy trong một container tạm từ image [`jlesage/firefox-esr`](https://hub.docker.com/r/jlesage/firefox-esr) trên cùng Docker host với ứng dụng. Với Docker Local, Server dùng Docker socket. Với môi trường Agent, dùng bản Companion Agent thông thường của repo này để chuyển tiếp Docker Exec hai chiều. Agent không cần cài Firefox. Khi phiên kết thúc, Docker xóa container browser và Agent vẫn hoạt động.

1. Pull cùng một image Firefox ESR trên **mỗi Docker host** cần mở phiên. Portainer không tự pull image. Để ghim phiên bản đã kiểm thử (26.12.2), dùng lệnh sau trên từng host.

   ```sh
   docker pull jlesage/firefox-esr@sha256:32c4fd822e87a9289f89f5b69447cf970c8f3a7d1a86b8c0e9b317aea6148fde
   ```

2. Vào **Settings → General → Remote browser → Browser image**. **Images from environment** chọn Docker host làm nguồn danh sách. **Browser image** là cấu hình chung cho mọi môi trường. Đổi nguồn sẽ bỏ lựa chọn chưa lưu và hiển thị lại giá trị đang dùng.
3. Chọn image để xem **Browser image availability**. Với image đã lưu, bấm **Check environments** để kiểm tra theo yêu cầu. Mỗi dòng ứng với một môi trường Docker Local hoặc Agent được hỗ trợ. Giao diện kiểm tra đúng tham chiếu image trong Docker, không tự pull và không chạy kiểm tra định kỳ.

   | Trạng thái | Ý nghĩa và cách xử lý |
   | --- | --- |
   | Available | Docker đã có image với nhãn và khai báo volume phù hợp. |
   | Missing | Host chưa có image theo tham chiếu đã chọn. Dùng **Open Images** để mở đúng môi trường trong tab mới và pull thủ công. |
   | Unsupported image | Nhãn hoặc khai báo volume không phù hợp. Chọn image Firefox ESR nguyên bản. |
   | Access denied | Kiểm tra quyền truy cập môi trường và Docker API. |
   | Unable to verify | Kiểm tra kết nối Docker hoặc Agent, sau đó bấm **Check environments**. |

4. Bấm **Save remote browser settings**. Giao diện kiểm tra lại image ở nguồn ngay trước khi gửi cấu hình. Khi đang tải danh sách hoặc chưa xác minh được image tại nguồn, nút lưu sẽ bị khóa. Vẫn có thể chọn **Not set** để xóa thiết lập cũ. Cảnh báo ở các host khác không chặn việc lưu. Hãy pull image trên từng host trước khi dùng. Khi mở phiên, Server kiểm tra lại image, giới hạn và tài nguyên tại host đích.
5. Nếu chưa lưu image trong Settings, Server dùng `PORTAINER_BROWSER_IMAGE` nếu có. Khi thay đổi biến này, tạo lại service Server theo [hướng dẫn Compose](README.md). Để tắt, chọn **Not set** và bỏ biến này trên Server. Tên image không xuất hiện trong API status công khai.

Nếu cấu hình đã lưu trỏ tới image Agent tích hợp Firefox trước đây, chọn lại image Firefox ESR riêng hoặc xóa cấu hình. Server từ chối image Agent trước khi tạo container phiên.

### Cấu hình Browser Worker

Quản trị viên mở **Settings → General → Remote browser → Browser Worker** hoặc bấm **Browser Worker** cạnh nút khởi động phiên trên trang Browser của container. Bấm **Save worker settings** để lưu cho các phiên mới trên tất cả Docker Local và Agent. Các phiên đang chạy giữ nguyên cấu hình. **Restore defaults** điền lại các giá trị cũ vào biểu mẫu, cần bấm lưu để áp dụng. Tab này lưu riêng với tab **Browser image**, nên có thể chuẩn bị cấu hình trước khi chọn image.

| Thông số | Mặc định | Phạm vi |
| --- | --- | --- |
| CPU limit | 500 millicores (0,5 CPU) | 100–4000 millicores |
| Memory limit | 768 MiB | 512–4096 MiB |
| Process limit | 512 PID | 128–2048 PID |
| Session timeout | 10 phút | 1–60 phút, tính từ lúc mở phiên |
| Resolution | 1280×720 | 1280×720, 1366×768, 1600×900 hoặc 1920×1080 |
| Frame rate | 15 FPS | 1–30 FPS |

Ví dụ, với một máy có 8 GiB RAM và worker đặt 1024 MiB, Portainer yêu cầu còn trống ít nhất khoảng 1,8 GiB trước khi mở phiên. Nếu cần giảm tải, hãy giảm độ phân giải hoặc FPS trước khi hạ trần RAM. Trần RAM hoặc PID quá thấp có thể làm Firefox dừng.

Cài đặt cũ tự dùng các giá trị mặc định trên. API quản trị trả cấu hình qua `GET /settings`. Khi gửi `PUT /settings`, cung cấp đủ sáu trường trong `RemoteBrowserWorker` để thay đổi hoặc bỏ qua cả đối tượng để giữ nguyên. Thay đổi được ghi vào audit log. Các thông số này không thể ghi đè từ URL mở phiên.

### Điều kiện vận hành

- Docker phải hỗ trợ giới hạn CPU, RAM, PID và có số liệu RAM host. Compose Local đã cấu hình sẵn. Với Agent, dùng [cấu hình Monitoring](METRICS.md). Riêng phần kiểm tra RAM cần `PORTAINER_METRICS_HOST_ROOT=/host` và bind mount `/proc/meminfo:/host/proc/meminfo:ro` trên Agent. Không gắn bất kỳ mount host nào vào Firefox.
- Truy cập Portainer qua HTTPS. Reverse proxy phía trước Portainer phải giữ Host và chuyển tiếp WebSocket upgrade. Kiểm tra chứng chỉ của ứng dụng nếu dùng HTTPS qua `127.0.0.1`. PoC luôn xác minh chứng chỉ.
- Chỉ dùng image tin cậy. Server kiểm tra nhãn `org.label-schema.name` và `org.label-schema.vcs-url` để nhận diện bố cục image. Nhãn không xác minh nguồn gốc image. Script phụ thuộc vào `Xvnc`, `nginx`, `openssl` và `timeout`. Khi đổi phiên bản, mở thử một phiên trước khi đưa vào dùng.

## Cách phiên hoạt động

1. Server truyền script khởi động và chính sách Firefox vào container tạm. Docker dùng `NetworkMode=container:<ID đầy đủ>` để Firefox truy cập loopback của ứng dụng. Container ứng dụng giữ nguyên filesystem, tiến trình và cấu hình cổng.
2. Trình xem noVNC tải khi mở phiên. WebSocket cùng origin với Portainer truyền hình và thao tác qua Docker Exec hai chiều. Trong container tạm, `nginx` và `openssl s_client` chuyển tiếp dữ liệu qua Unix socket riêng. Server lọc H.264 để tránh lỗi hiển thị với Xvnc của image này.
3. Không cần mở cổng 5800/5900, thêm route HAProxy hoặc sửa CORS cho Portainer. Cookie, HTTPS, chuyển hướng và CORS bên trong ứng dụng vẫn do Firefox và ứng dụng xử lý.
4. Docker gắn tmpfs tại `/config` để tránh tạo volume ẩn danh và tại `/etc/firefox` cho chính sách Firefox. Server từ chối image khai báo volume khác ngoài `/config`. File `nginx` yêu cầu `NET_BIND_SERVICE` trong bounding set. Worker chạy với UID 10001 và `no-new-privileges`.

## Dán văn bản

Bấm vào ô cần điền trong trình duyệt từ xa, bấm **Paste text**, dán văn bản vào khung rồi bấm **Paste into browser**. Giao diện gửi văn bản (tối đa 10.000 ký tự) vào clipboard của phiên và nhấn Ctrl+V. Nếu ô chưa được chọn, bấm vào ô rồi tự nhấn Ctrl+V. Terminal chạy trên web thường dùng tổ hợp khác, như Ctrl+Shift+V.

- Xvnc chạy với `-SendCutText=0`, nên nội dung sao chép trong phiên không được gửi về máy bạn.
- Văn bản nằm trong clipboard của phiên cho đến khi phiên kết thúc. Trang trong phiên chỉ đọc được nó khi bạn dán vào trang, hoặc khi bạn đồng ý với lời nhắc dán của Firefox.

## Giới hạn vận hành

- Chỉ dùng với **ứng dụng tin cậy**. URL ban đầu giới hạn ở `127.0.0.1`, HTTP(S), cổng 1–65535 và đường dẫn đơn giản. Không truyền khóa, mật khẩu, query hoặc fragment. Firefox có thể theo liên kết, chuyển hướng và truy cập các địa chỉ khác mà mạng của container đích cho phép. Kiosk không phải cơ chế cô lập mạng.
- Không hỗ trợ Swarm, Edge, Docker TCP trực tiếp, Podman, ứng dụng dùng host network hoặc dùng chung namespace của container khác. Từ chối container đặc quyền, mount Docker socket và các dịch vụ hạ tầng được nhận diện. Chỉ dùng với tài khoản quản trị đã đăng nhập Portainer.
- Mỗi tài khoản có tối đa một phiên trên một Server. Mỗi Docker daemon có tối đa một container `portainer-browser-session`. Tắt lưu mật khẩu và extension. Clipboard chỉ đi một chiều, xem [Dán văn bản](#dán-văn-bản). Profile nằm trên tmpfs riêng. Không hỗ trợ âm thanh hoặc chia sẻ phiên.
- Container tạm chạy UID/GID 10001, rootfs chỉ đọc, bỏ capabilities (ngoại lệ trong bounding set của `jlesage/firefox-esr`, xem ở trên), bật no-new-privileges, không gắn Docker socket. Portainer có thể áp trần CPU và RAM thấp hơn theo [chính sách tài nguyên](RUNTIME-LIMITS.md). Trang nặng có thể hết RAM và đóng phiên.
- Trước khi mở phiên, RAM khả dụng phải đủ cho toàn bộ mức RAM đã cấu hình của worker cộng phần dự phòng lớn hơn giữa 512 MiB và 10% RAM host. Trong phiên, Server kiểm tra quyền, trạng thái ứng dụng và phần RAM dự phòng mỗi 10 giây. Thiếu số liệu hoặc xuống dưới mức dự phòng sẽ kết thúc phiên. Kiểm tra định kỳ không bảo đảm chống mọi đợt cạn RAM.
- Đóng trang, ngắt kết nối, đăng xuất, dừng hoặc khởi động lại ứng dụng sẽ kết thúc phiên khi Server phát hiện. Server giới hạn phiên theo **Session timeout**. Worker dùng cùng thời lượng với bộ đếm riêng từ lúc khởi động và tự thoát ngay cả khi mất kết nối Agent. Docker tự xóa worker sau khi thoát. Nếu Docker hoặc Server gặp sự cố giữa tạo và khởi động, kiểm tra trạng thái `created`, image ID và nhãn `io.portainer.browser.session` trước khi quản trị viên xóa thủ công theo ID.
- Audit ghi thao tác `container.browser` và định danh đích. Không ghi hình hay nội dung phím bấm. Repo này không bật tự động phiên nào khi chỉ mở trang chi tiết container.

## Kiểm tra với ứng dụng chỉ nghe loopback

Cần có sẵn `python:3.13-alpine` và image Firefox ESR trên máy kiểm thử. Lệnh sau tạo ứng dụng và worker tạm, kiểm tra thao tác chuột, bàn phím, socket và thời hạn rồi dọn các container thử.

```sh
python3 -B deploy/standalone/tests/browser_runtime_smoke.py \
  jlesage/firefox-esr@sha256:32c4fd822e87a9289f89f5b69447cf970c8f3a7d1a86b8c0e9b317aea6148fde
```

Thêm `--resolution 1600x900 --fps 20` vào lệnh trên để thử cấu hình khác. Bài thử kiểm tra kích thước thực tế qua RFB và dùng thời hạn riêng 45 giây.

Để kiểm tra qua Server và Agent, chạy [fixture](tests/browser_session.py) bằng `python ... --serve` trong một container Python thử nghiệm có `--network=none`. Mở cổng 8080 từ màn hình Browser, click vào trang rồi gõ `poc21`. Trang sẽ hiện **Pointer and keyboard OK**. Sau khi ngắt kết nối, kiểm tra worker đã biến mất và Agent vẫn online. Thử lại với Docker Local.

Bài thử runtime độc lập có thể chạy trên Docker thiếu cgroup để xác minh đường truyền. Server mặc định từ chối mở phiên trên những host đó. Cần kiểm tra lại giới hạn tài nguyên, sandbox của Firefox và ứng dụng thực tế trên host đích trước khi dùng ngoài môi trường thử nghiệm.

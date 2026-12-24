# Quản lý file trong Docker volume

Trong **Volumes → Browse**, chọn **Edit text** cạnh file. Cửa sổ editor có số
dòng, tô màu JSON/YAML, **Save**, **Reload file**, **Close** và phím
**Ctrl/Cmd+S**. Save giữ cửa sổ mở và hiện **Saved and verified** sau khi đọc lại
đúng nội dung. Danh sách file được refresh sau khi lưu.

## Tạo thư mục và tải nhiều file

Vào **Volumes → Browse** trên node chứa volume. **Create directory** nhận
đường dẫn tương đối, ví dụ `test_sub1/test_sub_sub1/final_sub_directory`.
Agent tạo lần lượt các thư mục còn thiếu trong thư mục đang mở. Có thể nhập
lại cùng đường dẫn. Nếu một bước gặp lỗi, các thư mục đã tạo vẫn được giữ lại.

**Upload files** cho phép chọn nhiều file ở thư mục gốc hoặc thư mục con.
Tối đa ba file được gửi đồng thời tới đúng node và thư mục lúc chọn file.
File trùng tên trong cùng lượt chọn bị bỏ qua và báo lỗi. File thông thường
đã có sẵn trong volume sẽ được thay thế khi upload thành công. Kiểm tra
**Upload results** nếu có file thất bại. Danh sách được tải lại một lần
sau khi có ít nhất một file thành công.

### Cấu hình Agent và quyền ghi

- Dùng đồng bộ bản Server và [Agent của repo](agent/Dockerfile) trên node đích
  để tạo thư mục và áp dụng các kiểm tra ghi file dưới đây. Agent cũ vẫn nhận
  từng request upload v2 theo hành vi của phiên bản đó. Khi Agent chưa hỗ trợ
  tạo thư mục, Portainer yêu cầu cập nhật Agent.
- Agent Linux cần kernel có `openat2` (từ 5.6) và filesystem hỗ trợ
  `renameat2` với `RENAME_NOREPLACE`. Mount volume cần ghi vào Agent theo
  đường dẫn Docker trả về trong `Mountpoint`. Có thể giữ `/host` chỉ đọc và
  chỉ cấp mount ghi cho từng volume cần quản lý. Việc một container ứng dụng
  gắn volume ở chế độ chỉ đọc không quyết định quyền ghi của Agent.
- UI, Server và Agent kiểm tra đường dẫn tạo thư mục. Mỗi tên tối đa 255 byte
  UTF-8, cả đường dẫn tính từ gốc volume tối đa 4096 byte và 64 cấp.
  Không dùng đường dẫn tuyệt đối, phần rỗng, `.`, `..`, dấu hai chấm, gạch
  chéo ngược, ký tự điều khiển hoặc khoảng trắng ở đầu và cuối mỗi tên.
- Agent kiểm tra lại volume qua Docker trên node đích. Thao tác tạo thư mục
  và upload v2 từ chối symbolic link và mount lồng bên dưới volume.
  File upload được ghi vào file tạm cùng thư mục rồi đổi tên khi ghi xong.
  Agent từ chối ghi đè thư mục, file đặc biệt và file có nhiều hard link.
- Thư mục và file mới kế thừa UID/GID của thư mục cha. Quyền lấy từ thư mục
  cha, giới hạn ở `0775` cho thư mục và `0664` cho file mới. Thư mục đã có
  giữ nguyên quyền. Nếu ứng dụng chạy bằng UID khác chủ volume, hãy chuẩn bị
  thư mục cha với UID/GID phù hợp. Upload thay file có thể đổi inode.
- **Create directory** dùng cùng quyền ghi với **Upload files**. Request
  `POST /api/endpoints/{id}/docker/v2/browse/mkdir` cần ba tham số query
  `volumeID`, `parent` (thư mục hiện tại, ví dụ `/`) và `path` (đường dẫn
  tương đối). Agent trả `204` khi thư mục đã sẵn sàng.

## Phạm vi của Volume Browser và Edit text

- Hỗ trợ trên cả environment **Docker Agent** và **Docker Local** (Linux Docker
  socket `unix:///var/run/docker.sock`, kể cả Docker Desktop Linux containers).
- Với **Docker Local**, mount thư mục Docker volumes vào container Portainer
  (mặc định `${DOCKER_VOLUMES_ROOT:-/var/lib/docker/volumes}:/var/lib/docker/volumes`
  trong [compose.yaml](compose.yaml); giữ `/host` chỉ đọc). Nếu host dùng Docker
  `data-root` khác hoặc mount ở đường dẫn khác trong container, đặt
  `PORTAINER_LOCAL_VOLUMES_ROOT`. Khi chỉ có `/host` mount chỉ đọc, Portainer
  vẫn cho phép duyệt/tải xuống và trả lỗi `403` rõ ràng khi ghi.
- Trên **Docker Local**, các thao tác `ls`, `get`, `put`, `mkdir`, `rename`,
  `delete` và `text` đều dùng `openat2` (`RESOLVE_BENEATH | RESOLVE_NO_SYMLINKS | RESOLVE_NO_XDEV`)
  và `renameat2(RENAME_NOREPLACE)`. Host browser (`volumeID` rỗng), remote TCP
  Docker, Kubernetes và Edge Agent Edit text vẫn bị chặn; với non-global-admin,
  volume chứa dữ liệu nội bộ của Portainer (`/data`, `PORTAINER_STACK_CONFIG_ROOT`)
  và volume collector được quản lý tiếp tục bị chặn.
- File UTF-8 tối đa **1 MiB**: `.conf`, `.json`, `.yaml`, `.txt`, `.env` và các
  file văn bản khác; không chỉ dựa vào đuôi file để kết luận là text.
- File nhị phân/UTF-8 không hợp lệ bị từ chối. JSON có đuôi `.json` phải hợp lệ
  trước khi lưu; JSON lỗi sẵn vẫn mở được để sửa.
- Giữ BOM UTF-8 và LF/CRLF của file. File trộn LF/CRLF hoặc chỉ CR không được
  sửa nhanh để tránh thay đổi định dạng âm thầm; dùng download/upload.
- Có thể lưu file text rỗng; file `.json` rỗng bị từ chối vì không phải JSON hợp lệ.
- Lưu trực tiếp vào file đang có, giữ owner/group/mode an toàn. Không tự restart
  container, apply stack config hay ghi vào kho phiên bản cấu hình stack. Ứng
  dụng có thể cần reload/restart để dùng file.
- Không bổ sung host browser cho Docker Local, cũng không hỗ trợ Docker API từ
  xa qua TCP, Kubernetes hay Edge Agent cho Edit text.

## Bản nháp và xung đột

API trả SHA-256 của toàn bộ bytes làm `Version`. Save kiểm tra phiên bản hiện
tại trước khi ghi. File đã đổi trả **409**; bản nháp trong editor được giữ nguyên,
người dùng có thể copy trước khi chọn **Reload file**. Đóng/reload/chuyển trang
khi có thay đổi chưa lưu sẽ có nhắc bỏ bản nháp. Không lưu nội dung editor vào
localStorage hoặc cache React Query.

Các Save qua editor trên cùng instance Portainer được tuần tự hóa. Đây không
phải khóa filesystem: ứng dụng, upload cũ hoặc công cụ khác vẫn có thể ghi trong
khoảng giữa kiểm tra và lưu. Server đọc lại để xác nhận; nếu không xác nhận
được, UI giữ bản nháp và yêu cầu reload trước khi thử lại. Việc ghi của Agent là
ghi trực tiếp, không phải atomic rename hay cơ chế backup/versioning.

## Phân quyền

- Global Admin và **Environment Admin** được sửa volume trong environment được
  cấp. Quyền Agent mới của Environment Admin giới hạn ở volume, không mở host
  browser hoặc API v1 tùy ý.
- Read-only, Helpdesk, Operator và Standard theo bộ role tùy chỉnh tiếp tục
  không có quyền đọc/ghi file tùy ý.
- User CE chưa gán role tùy chỉnh tuân theo quyền volume/stack hiện có và
  `allowVolumeBrowserForRegularUsers`. Stack policy vẫn chặn đường ghi trực tiếp
  theo ranh giới đã thiết lập trước đó.
- Mỗi request kiểm tra lại quyền; nội dung file có thể chứa thông tin nhạy cảm,
  nên editor chỉ xuất hiện khi có cả quyền đọc và upload file. Metadata không
  được dùng để bỏ qua kiểm tra quyền ở backend.

## API

```text
GET /api/endpoints/{id}/docker/v2/browse/text?volumeID={volume}&path=/app/config.json
PUT /api/endpoints/{id}/docker/v2/browse/text?volumeID={volume}&path=/app/config.json
```

GET và PUT thành công trả `{ "Content": "...", "Version": "sha256..." }`.
PUT yêu cầu cả hai trường, từ chối trường lạ. File phải có sẵn khi đọc kiểm tra.
Response có `Cache-Control: no-store`; giới hạn text 1 MiB, thời gian request
30 giây; ID volume và đường dẫn được kiểm tra trước khi gọi Agent.

Agent 2.45.3 `WriteBigFile` ở API upload v2 không dùng `O_TRUNC`, có thể để lại
bytes cuối khi upload nội dung ngắn hơn. Editor dùng API ghi v1 tương thích
trong Agent **sau khi** hoàn tất kiểm tra quyền volume v2; API v1 đó dùng
`os.WriteFile` và truncate đúng. Không cấp trực tiếp quyền proxy v1 cho role.
Nguồn: [Agent filesystem 2.45.3](https://github.com/portainer/agent/blob/2.45.3/filesystem/filesystem.go),
[Agent browse handlers](https://github.com/portainer/agent/blob/2.45.3/http/handler/browse/browse_put.go).

## Kiểm thử

```powershell
$env:PORTAINER_TEST_IMAGE = 'portainer-custom:2.45.3-volume-editor'
python deploy/standalone/tests/volume_editor_smoke.py
```

Script tạo Portainer DB, Agent, network, volume và tài khoản test riêng, rồi dọn
đúng các resource đó. Chỉ cổng UI test được bind localhost; Agent ở trong network
test. Không sửa volume của ứng dụng đang chạy.

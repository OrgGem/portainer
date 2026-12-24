# Git Credentials trên Portainer CE

Một **Git credential** lưu tài khoản Git, PAT, máy chủ và phạm vi repository. Một **Source** trỏ tới một repository và có thể dùng credential đó. Các **Workflow** tiếp tục trỏ tới Source theo ID và giữ ref, đường dẫn file, hash của từng artifact. Vì vậy hai repo của cùng nhóm có thể dùng chung một PAT mà vẫn có quyền truy cập, lịch polling và quy trình phê duyệt riêng.

## Tạo credential và chọn cho nhiều repo

1. Đăng nhập bằng tài khoản quản trị Portainer. Vào **App Delivery → Git Credentials → Add credential**.
2. Chọn GitHub, GitLab, Bitbucket, Gitea, Forgejo hoặc **Other Git server**. Nhập tên dễ nhận biết, ví dụ `platform-read`, máy chủ HTTPS, username và PAT có quyền đọc các repo cần triển khai. Dùng một credential riêng cho mỗi máy chủ.
3. Với hai repo `https://gitlab.example.com/platform/app-a` và `https://gitlab.example.com/platform/app-b`, đặt server là `https://gitlab.example.com`. Đặt **Repository scope** là `platform` cho cả nhóm hoặc `platform/app-a, platform/app-b` để thu hẹp phạm vi. Kiểm tra theo từng thành phần đường dẫn, phân biệt chữ hoa và chữ thường. `platform` không khớp với `platform-old`. Để trống sẽ cho phép toàn bộ repo thuộc máy chủ mà PAT đọc được. URL không cần hậu tố `.git` (nhất quán với chuẩn lưu Source).
4. Có thể nhập **Expiration date** theo ngày cuối cùng được phép dùng token, tính theo UTC. Đây là mốc do quản trị viên nhập. Git provider vẫn có thể thu hồi PAT sớm hơn. Cảnh báo xuất hiện trước 14 ngày.
5. Chọn user và team được phép liên kết credential với Source mới. Mặc định chỉ quản trị viên sử dụng được. Nhập một URL repo và chọn **Test connection**, sau đó chọn **Create credential**.
6. Vào **App Delivery → Sources → Add new**. Nhập tên, URL repository, chọn **Saved credential** và `platform-read`. Chờ **Connection successful**, chọn quyền truy cập Source rồi lưu. Lặp lại cho repo thứ hai. Có thể dùng **Manual** cho PAT riêng hoặc **None (public)** cho repo công khai.
7. Dùng Source trong quy trình tạo hoặc cập nhật stack. Tại **Git Credentials → tên credential → Usage**, kiểm tra các Source và Workflow được liên kết. Mỗi Workflow chỉ xuất hiện một lần dù có nhiều file.

## Chuyển đổi từng Source hoặc theo nhóm

Source hiện có tiếp tục dùng cấu hình cũ cho đến khi quản trị viên chủ động chuyển đổi.

- Với Source HTTPS đang lưu PAT riêng, chọn **Sources → tên Source → Settings → Save as credential**. Portainer đề xuất giới hạn cho repo đó. Có thể điều chỉnh phạm vi để dùng chung. Server kiểm tra PAT trên repo ban đầu rồi lưu credential và thay PAT trong Source bằng ID trong cùng một giao dịch. Giao diện không đọc lại PAT.
- Với credential có sẵn, chọn **Assign sources**, lọc theo tên hoặc URL, đánh dấu các Source rồi chọn **Preview assignment**. Xem từng kết quả trước khi chọn **Apply assignment**. Server kiểm tra lại mọi repo khi áp dụng. Nếu một repo lỗi, một Source bị sửa trong lúc kiểm tra hoặc có liên kết trùng URL và credential, cả nhóm giữ nguyên.
- Liên kết thành công sẽ thay thế thông tin xác thực cũ của các Source đã chọn. Để chuyển ngược, chọn credential khác hoặc nhập PAT ở chế độ **Manual**. Portainer không giữ một bản PAT cũ để khôi phục sau khi đã chuyển thành công.

## Thay PAT và xem trạng thái

Mở **Settings**, nhập **New access token**. Để trống URL khi thử kết nối để kiểm tra tất cả Source đang dùng credential. **Rotate token** kiểm tra lại toàn bộ trước khi lưu. Nên thu hồi token cũ tại Git provider sau khi xác nhận thử nghiệm thành công. Portainer từ chối xóa credential còn được sử dụng.

Trạng thái nguồn lấy từ lần kiểm tra gần nhất. **Unknown** xuất hiện khi chưa đủ thông tin. Cảnh báo hết hạn được ưu tiên hiển thị. **History** lưu tối đa 100 sự kiện gần nhất của credential, gồm thao tác tạo, kiểm tra credential đã lưu, cập nhật, gán theo nhóm và thay PAT. Đổi phiên bản credential có thể làm cho yêu cầu phê duyệt đã tạo trước đó cần xem xét lại.

## Quyền và kết nối

- Quản trị viên toàn cục quản lý credential. Quyền dùng credential cho phép chọn nó để kết nối Source trong phạm vi được cấp. Quyền đọc một Source cho phép dùng kết nối của chính repo đó. Người chỉ được cấp quyền đọc Source không được mang credential sang repo khác. Thu hồi quyền chọn credential không tự ngắt các Source đã liên kết. Muốn ngừng quyền truy cập repo, chỉnh quyền của Source hoặc ngắt liên kết.
- Chỉ hỗ trợ HTTPS có chứng chỉ được Portainer Server tin cậy. Với Git nội bộ, cài CA cho Server. Không bật **Skip TLS Verification**. Các URL nhúng mật khẩu, query, fragment hoặc vượt phạm vi repo bị từ chối. Source và kiểm tra kết nối dùng chuẩn URL không có `.git`; khi máy chủ Git yêu cầu hậu tố `.git` trong quá trình kiểm tra hoặc thao tác Git, Portainer tự động thử lại với `.git` trên cùng máy chủ mà không bắt buộc người dùng phải nhập `.git`. Các redirect có xác thực khác bị chặn. Dùng URL chính thức sau khi đổi tên hoặc chuyển repo.
- Portainer Server lấy PAT khi thao tác Git, gồm kiểm tra kết nối, preview, checkout, polling, webhook và deploy. Với Docker Local và Agent thông thường, Agent không cần PAT hay khóa giải mã. Luồng đặc biệt dùng `compose-unpacker` từ xa bị chặn cho credential này vì cơ chế đó nhận mật khẩu qua tham số dòng lệnh.

## Sao lưu và khôi phục

Server mã hóa PAT bằng AES-256-GCM. Lần lưu đầu tiên tạo `git-credentials.key` trong thư mục dữ liệu của Server, mặc định `/data/git-credentials.key`, với quyền `0600` trên Linux. Có thể cấp sẵn khóa bằng biến `PORTAINER_GIT_CREDENTIAL_KEY_FILE` trỏ tới tệp 32 byte nhị phân, chỉ đọc, trước khi tạo credential đầu tiên.

**Sao lưu riêng khóa này và bảo vệ quyền truy cập.** Bản backup Portainer chứa bản ghi đã mã hóa trong cơ sở dữ liệu. Tệp khóa riêng không nằm trong danh sách tệp của gói backup. Khi khôi phục trên host khác, cung cấp lại đúng khóa trước khi sử dụng. Giữ lại khóa nếu chuyển từ đường dẫn mặc định sang tệp mount. Thiếu khóa hoặc dùng sai khóa sẽ khiến server không thể đọc PAT. Tệp export JSON độc lập không thay thế bản backup cơ sở dữ liệu và khóa.
